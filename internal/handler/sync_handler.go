package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"gymrat/internal/middleware"
	"gymrat/internal/model"
)

// Batas body batch sync push. Ini SENGAJA jauh di atas batas foto 2 MB:
// sync awal dari HP bisa berisi ratusan baris. Nginx harus punya
// client_max_body_size yang setara khusus untuk /api/sync/push
// (lihat deploy/nginx/gymrat.conf).
const maxSyncBodyBytes = 32 << 20 // 32 MB

// SyncStore adalah kebutuhan handler dari repository.
type SyncStore interface {
	Push(ctx context.Context, userID string, data model.SyncPush) (map[string]int, error)
	FetchSince(ctx context.Context, userID string, since time.Time) (model.SyncPush, error)
}

type SyncHandler struct {
	store  SyncStore
	logger *slog.Logger
}

func NewSyncHandler(store SyncStore, logger *slog.Logger) *SyncHandler {
	return &SyncHandler{store: store, logger: logger}
}

// Push menangani POST /api/sync/push (di belakang SessionMiddleware).
//
// Body: objek berisi array per tabel (splits, workout_days, exercises,
// workout_sessions, set_logs, food_presets, nutrition_logs). Setiap baris
// wajib punya id UUID dan updated_at ISO-8601. Pencocokan konflik memakai
// Last-Writer-Wins per id berdasarkan updated_at; baris yang kalah tidak
// diterapkan dan tidak dihitung pada field "accepted" respons.
func (h *SyncHandler) Push(w http.ResponseWriter, r *http.Request) {
	session, ok := middleware.SessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Sesi login tidak ditemukan.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSyncBodyBytes)

	var req model.SyncPush
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Payload sync melebihi 32 MB.")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "Body JSON sync tidak valid.")
		return
	}
	if err := normalizeAndValidateSyncPush(&req); err != nil {
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error())
		return
	}

	counts, err := h.store.Push(r.Context(), session.UserID, req)
	if err != nil {
		h.logger.Error("sync push failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Sync gagal di server. Data kamu tetap aman di HP; coba lagi nanti.")
		return
	}
	writeJSON(w, http.StatusOK, model.SyncPushResponse{
		Accepted:   counts,
		ServerTime: time.Now().UTC(),
	})
}

// Pull menangani GET /api/sync/pull?since=<ISO8601> (di belakang
// SessionMiddleware). Mengembalikan seluruh baris dengan
// updated_at > since, termasuk tombstone terhapus, dan server_time
// sebagai watermark yang disimpan client untuk pull berikutnya.
// Tanpa parameter since, seluruh data dikembalikan (sync pertama).
func (h *SyncHandler) Pull(w http.ResponseWriter, r *http.Request) {
	session, ok := middleware.SessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Sesi login tidak ditemukan.")
		return
	}
	since := time.Unix(0, 0).UTC()
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Parameter since harus timestamp ISO-8601, misalnya 2026-01-01T00:00:00Z.")
			return
		}
		since = parsed.UTC()
	}

	data, err := h.store.FetchSince(r.Context(), session.UserID, since)
	if err != nil {
		h.logger.Error("sync pull failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Gagal mengambil data sync dari server.")
		return
	}

	// Watermark = since bila tidak ada data, atau updated_at terbesar
	// yang benar-benar terkirim. Memakai waktu "sekarang" buta bisa
	// melewatkan baris yang masuk di antara SELECT dan respons.
	watermark := since
	consider := func(t time.Time) {
		if t.After(watermark) {
			watermark = t
		}
	}
	for _, row := range data.Splits {
		consider(row.UpdatedAt)
	}
	for _, row := range data.WorkoutDays {
		consider(row.UpdatedAt)
	}
	for _, row := range data.Exercises {
		consider(row.UpdatedAt)
	}
	for _, row := range data.WorkoutSessions {
		consider(row.UpdatedAt)
	}
	for _, row := range data.SetLogs {
		consider(row.UpdatedAt)
	}
	for _, row := range data.FoodPresets {
		consider(row.UpdatedAt)
	}
	for _, row := range data.NutritionLogs {
		consider(row.UpdatedAt)
	}

	writeJSON(w, http.StatusOK, model.SyncPullResponse{
		ServerTime: watermark,
		SyncPush:   data,
	})
}

// normalizeAndValidateSyncPush menormalkan semua UUID ke lowercase
// (kontrak kolom ascii_bin) dan menolak payload yang jelas rusak lebih
// awal dengan pesan per field, alih-alih error SQL generik dari MySQL.
func normalizeAndValidateSyncPush(data *model.SyncPush) error {
	for i := range data.Splits {
		row := &data.Splits[i]
		var err error
		if row.ID, err = checkUUID("splits", i, "id", row.ID); err != nil {
			return err
		}
		if strings.TrimSpace(row.Name) == "" {
			return fmt.Errorf("splits[%d].name wajib diisi", i)
		}
		if err := checkSyncTimes("splits", i, row.CreatedAt, row.UpdatedAt); err != nil {
			return err
		}
		if err := checkJSON("splits", i, "meta", row.Meta); err != nil {
			return err
		}
	}
	for i := range data.WorkoutDays {
		row := &data.WorkoutDays[i]
		var err error
		if row.ID, err = checkUUID("workout_days", i, "id", row.ID); err != nil {
			return err
		}
		if row.SplitID, err = checkUUID("workout_days", i, "split_id", row.SplitID); err != nil {
			return err
		}
		if row.DayOfWeek != nil && (*row.DayOfWeek < 1 || *row.DayOfWeek > 7) {
			return fmt.Errorf("workout_days[%d].day_of_week harus 1-7 atau null", i)
		}
		if err := checkSyncTimes("workout_days", i, row.CreatedAt, row.UpdatedAt); err != nil {
			return err
		}
		if err := checkJSON("workout_days", i, "meta", row.Meta); err != nil {
			return err
		}
	}
	for i := range data.Exercises {
		row := &data.Exercises[i]
		var err error
		if row.ID, err = checkUUID("exercises", i, "id", row.ID); err != nil {
			return err
		}
		if strings.TrimSpace(row.Name) == "" {
			return fmt.Errorf("exercises[%d].name wajib diisi", i)
		}
		if err := checkSyncTimes("exercises", i, row.CreatedAt, row.UpdatedAt); err != nil {
			return err
		}
		if err := checkJSON("exercises", i, "meta", row.Meta); err != nil {
			return err
		}
	}
	for i := range data.WorkoutSessions {
		row := &data.WorkoutSessions[i]
		var err error
		if row.ID, err = checkUUID("workout_sessions", i, "id", row.ID); err != nil {
			return err
		}
		if err = checkUUIDPtr(row.WorkoutDayID); err != nil {
			return fmt.Errorf("workout_sessions[%d].workout_day_id: %w", i, err)
		}
		if err = checkUUIDPtr(row.SplitID); err != nil {
			return fmt.Errorf("workout_sessions[%d].split_id: %w", i, err)
		}
		switch row.Status {
		case "in_progress", "completed", "abandoned":
		default:
			return fmt.Errorf("workout_sessions[%d].status harus in_progress/completed/abandoned", i)
		}
		if row.StartedAt.IsZero() {
			return fmt.Errorf("workout_sessions[%d].started_at wajib diisi", i)
		}
		if row.FinishedAt != nil && row.FinishedAt.Before(row.StartedAt) {
			return fmt.Errorf("workout_sessions[%d].finished_at lebih awal dari started_at", i)
		}
		if err := checkSyncTimes("workout_sessions", i, row.CreatedAt, row.UpdatedAt); err != nil {
			return err
		}
		if err := checkJSON("workout_sessions", i, "meta", row.Meta); err != nil {
			return err
		}
	}
	for i := range data.SetLogs {
		row := &data.SetLogs[i]
		var err error
		if row.ID, err = checkUUID("set_logs", i, "id", row.ID); err != nil {
			return err
		}
		if row.WorkoutSessionID, err = checkUUID("set_logs", i, "workout_session_id", row.WorkoutSessionID); err != nil {
			return err
		}
		if row.ExerciseID, err = checkUUID("set_logs", i, "exercise_id", row.ExerciseID); err != nil {
			return err
		}
		if row.SetNumber < 1 {
			return fmt.Errorf("set_logs[%d].set_number minimal 1", i)
		}
		if err := checkSyncTimes("set_logs", i, row.CreatedAt, row.UpdatedAt); err != nil {
			return err
		}
		if err := checkJSON("set_logs", i, "meta", row.Meta); err != nil {
			return err
		}
	}
	for i := range data.FoodPresets {
		row := &data.FoodPresets[i]
		var err error
		if row.ID, err = checkUUID("food_presets", i, "id", row.ID); err != nil {
			return err
		}
		if strings.TrimSpace(row.Name) == "" {
			return fmt.Errorf("food_presets[%d].name wajib diisi", i)
		}
		if err := checkSyncTimes("food_presets", i, row.CreatedAt, row.UpdatedAt); err != nil {
			return err
		}
		if err := checkJSON("food_presets", i, "meta", row.Meta); err != nil {
			return err
		}
	}
	for i := range data.NutritionLogs {
		row := &data.NutritionLogs[i]
		var err error
		if row.ID, err = checkUUID("nutrition_logs", i, "id", row.ID); err != nil {
			return err
		}
		if err = checkUUIDPtr(row.PresetID); err != nil {
			return fmt.Errorf("nutrition_logs[%d].preset_id: %w", i, err)
		}
		switch row.MealType {
		case "breakfast", "lunch", "dinner", "snack":
		default:
			return fmt.Errorf("nutrition_logs[%d].meal_type harus breakfast/lunch/dinner/snack", i)
		}
		switch row.Source {
		case "manual", "photo_ai", "preset":
		default:
			return fmt.Errorf("nutrition_logs[%d].source harus manual/photo_ai/preset", i)
		}
		if strings.TrimSpace(row.FoodName) == "" {
			return fmt.Errorf("nutrition_logs[%d].food_name wajib diisi", i)
		}
		if row.LoggedAt.IsZero() {
			return fmt.Errorf("nutrition_logs[%d].logged_at wajib diisi", i)
		}
		if err := checkSyncTimes("nutrition_logs", i, row.CreatedAt, row.UpdatedAt); err != nil {
			return err
		}
		if err := checkJSON("nutrition_logs", i, "meta", row.Meta); err != nil {
			return err
		}
		if err := checkJSON("nutrition_logs", i, "photo_analysis", row.PhotoAnalysis); err != nil {
			return err
		}
	}
	return nil
}

func checkUUID(table string, idx int, field, value string) (string, error) {
	normalized := model.NormalizeUUID(value)
	if !model.IsUUID(normalized) {
		return "", fmt.Errorf("%s[%d].%s harus UUID yang valid, dapat %q", table, idx, field, value)
	}
	return normalized, nil
}

func checkUUIDPtr(value *string) error {
	if value == nil {
		return nil
	}
	normalized := model.NormalizeUUID(*value)
	if !model.IsUUID(normalized) {
		return fmt.Errorf("harus UUID yang valid, dapat %q", *value)
	}
	*value = normalized
	return nil
}

func checkSyncTimes(table string, idx int, createdAt, updatedAt time.Time) error {
	if updatedAt.IsZero() {
		return fmt.Errorf("%s[%d].updated_at wajib diisi (ISO-8601)", table, idx)
	}
	_ = createdAt // boleh kosong: repository mengisinya dari updated_at
	return nil
}

func checkJSON(table string, idx int, field string, raw json.RawMessage) error {
	if len(raw) > 0 && !json.Valid(raw) {
		return fmt.Errorf("%s[%d].%s harus JSON yang valid", table, idx, field)
	}
	return nil
}
