package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"gymrat/internal/middleware"
	"gymrat/internal/model"
	"gymrat/internal/service"
)

const defaultMaxPhotoBytes = 2 << 20 // 2 MB

// PhotoAnalyzer adalah kebutuhan handler dari Gemini service.
type PhotoAnalyzer interface {
	Analyze(ctx context.Context, image []byte) (*model.GeminiAnalysis, error)
}

// NutritionStore adalah kebutuhan handler dari repository.
type NutritionStore interface {
	CreateNutritionLogs(ctx context.Context, userID string, logs []model.NutritionLog) error
}

type NutritionHandler struct {
	analyzer      PhotoAnalyzer
	store         NutritionStore
	logger        *slog.Logger
	maxPhotoBytes int64
}

func NewNutritionHandler(analyzer PhotoAnalyzer, store NutritionStore, logger *slog.Logger, maxPhotoBytes int64) *NutritionHandler {
	if maxPhotoBytes <= 0 {
		maxPhotoBytes = defaultMaxPhotoBytes
	}
	return &NutritionHandler{analyzer: analyzer, store: store, logger: logger, maxPhotoBytes: maxPhotoBytes}
}

// AnalyzePhoto menangani POST /api/nutrition/analyze-photo
// (di belakang SessionMiddleware + DailyLimiter).
//
// Request: multipart/form-data dengan field file wajib "image" (<= 2 MB),
// field teks opsional "meal_type" (breakfast/lunch/dinner/snack, default
// lunch) dan "logged_at" (ISO-8601, default sekarang UTC).
//
// Alur: foto dibatasi MaxBytesReader -> dikirim ke Gemini -> satu baris
// nutrition_logs disimpan per item makanan (source=photo_ai, raw analisis
// ikut disimpan sebagai audit) -> 201 dengan logs + items + total.
func (h *NutritionHandler) AnalyzePhoto(w http.ResponseWriter, r *http.Request) {
	session, ok := middleware.SessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Sesi login tidak ditemukan.")
		return
	}
	// Batas keras di level HTTP: body yang lebih besar ditolak saat dibaca,
	// bukan setelah seluruhnya masuk memori.
	r.Body = http.MaxBytesReader(w, r.Body, h.maxPhotoBytes)

	if err := r.ParseMultipartForm(h.maxPhotoBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "photo_too_large", "Ukuran foto melebihi batas 2 MB.")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_multipart", "Request harus multipart/form-data dengan field image.")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	file, header, err := r.FormFile("image")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_multipart", "Field file \"image\" wajib ada.")
		return
	}
	defer file.Close()

	if header.Size > h.maxPhotoBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "photo_too_large", "Ukuran foto melebihi batas 2 MB.")
		return
	}
	image, err := io.ReadAll(io.LimitReader(file, h.maxPhotoBytes+1))
	if err != nil {
		h.logger.Error("read uploaded photo failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Gagal membaca foto yang diunggah.")
		return
	}
	if int64(len(image)) > h.maxPhotoBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "photo_too_large", "Ukuran foto melebihi batas 2 MB.")
		return
	}

	mealType := strings.TrimSpace(r.FormValue("meal_type"))
	if mealType == "" {
		mealType = "lunch"
	}
	switch mealType {
	case "breakfast", "lunch", "dinner", "snack":
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "meal_type harus breakfast/lunch/dinner/snack.")
		return
	}

	loggedAt := time.Now().UTC()
	if raw := strings.TrimSpace(r.FormValue("logged_at")); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "logged_at harus timestamp ISO-8601.")
			return
		}
		loggedAt = parsed.UTC()
	}

	analysis, err := h.analyzer.Analyze(r.Context(), image)
	switch {
	case errors.Is(err, service.ErrUnsupportedMediaType):
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Format gambar tidak didukung. Gunakan JPEG, PNG, WebP, atau GIF.")
		return
	case errors.Is(err, service.ErrInvalidGeminiResponse):
		h.logger.Error("gemini returned invalid response", "error", err)
		writeError(w, http.StatusBadGateway, "gemini_invalid_response", "Analisis AI tidak terbaca. Coba foto yang lebih jelas.")
		return
	case err != nil:
		// Gagal di hulu (timeout/jaringan/status Gemini): 502 agar client
		// bisa membedakan dari kesalahan server sendiri dan me-retry.
		h.logger.Error("gemini analyze failed", "error", err)
		writeError(w, http.StatusBadGateway, "gemini_unavailable", "Layanan analisis AI sedang tidak tersedia. Coba lagi nanti.")
		return
	}
	if analysis == nil || len(analysis.Items) == 0 {
		writeError(w, http.StatusBadGateway, "gemini_invalid_response", "AI tidak menemukan makanan pada foto ini.")
		return
	}

	photoAnalysisJSON, err := json.Marshal(analysis)
	if err != nil {
		h.logger.Error("marshal gemini analysis failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Hasil analisis gagal diproses.")
		return
	}

	now := time.Now().UTC()
	logs := make([]model.NutritionLog, 0, len(analysis.Items))
	for _, item := range analysis.Items {
		estimasi := item.EstimasiGram
		logs = append(logs, model.NutritionLog{
			ID:            model.NewUUID(),
			LoggedAt:      loggedAt,
			MealType:      mealType,
			FoodName:      item.NamaMakanan,
			EstimasiGram:  &estimasi,
			KaloriKkal:    item.KaloriKkal,
			ProteinG:      item.ProteinG,
			KarbohidratG:  item.KarbohidratG,
			LemakG:        item.LemakG,
			Source:        "photo_ai",
			PhotoAnalysis: photoAnalysisJSON,
			Meta:          json.RawMessage(`{}`),
			CreatedAt:     now,
			UpdatedAt:     now,
		})
	}

	if err := h.store.CreateNutritionLogs(r.Context(), session.UserID, logs); err != nil {
		h.logger.Error("store nutrition logs failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Hasil analisis gagal disimpan. Coba lagi nanti.")
		return
	}

	writeJSON(w, http.StatusCreated, model.AnalyzePhotoResponse{
		Logs:  logs,
		Items: analysis.Items,
		Total: analysis.Total,
	})
}
