package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gymrat/internal/model"
)

// querier adalah irisan *sql.Tx dan *sql.DB yang dipakai helper upsert.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Push menerapkan batch perubahan dari client dalam SATU transaksi:
// semua tabel berhasil, atau semua digagalkan (rollback).
//
// Urutan proses mengikuti dependensi foreign key (split -> workout_day ->
// workout_session -> set_log; exercise sebelum set_log; preset sebelum
// nutrition_log), bukan urutan field di JSON.
//
// Konflik diselesaikan Last-Writer-Wins per baris berdasarkan updated_at:
// baris dari client hanya diterapkan bila updated_at-nya >= milik server.
// Mengembalikan hitungan baris yang benar-benar diterapkan per tabel.
func (s *Store) Push(ctx context.Context, userID string, data model.SyncPush) (map[string]int, error) {
	userID = model.NormalizeUUID(userID)
	counts := map[string]int{
		"splits": 0, "workout_days": 0, "exercises": 0, "workout_sessions": 0,
		"set_logs": 0, "food_presets": 0, "nutrition_logs": 0,
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin sync push: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for i := range data.Splits {
		applied, err := upsertSplit(ctx, tx, userID, &data.Splits[i])
		if err != nil {
			return nil, err
		}
		if applied {
			counts["splits"]++
		}
	}
	for i := range data.WorkoutDays {
		applied, err := upsertWorkoutDay(ctx, tx, userID, &data.WorkoutDays[i])
		if err != nil {
			return nil, err
		}
		if applied {
			counts["workout_days"]++
		}
	}
	for i := range data.Exercises {
		applied, err := upsertExercise(ctx, tx, userID, &data.Exercises[i])
		if err != nil {
			return nil, err
		}
		if applied {
			counts["exercises"]++
		}
	}
	for i := range data.WorkoutSessions {
		applied, err := upsertWorkoutSession(ctx, tx, userID, &data.WorkoutSessions[i])
		if err != nil {
			return nil, err
		}
		if applied {
			counts["workout_sessions"]++
		}
	}
	for i := range data.SetLogs {
		applied, err := upsertSetLog(ctx, tx, userID, &data.SetLogs[i])
		if err != nil {
			return nil, err
		}
		if applied {
			counts["set_logs"]++
		}
	}
	for i := range data.FoodPresets {
		applied, err := upsertFoodPreset(ctx, tx, userID, &data.FoodPresets[i])
		if err != nil {
			return nil, err
		}
		if applied {
			counts["food_presets"]++
		}
	}
	for i := range data.NutritionLogs {
		applied, err := upsertNutritionLog(ctx, tx, userID, &data.NutritionLogs[i])
		if err != nil {
			return nil, err
		}
		if applied {
			counts["nutrition_logs"]++
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit sync push: %w", err)
	}
	return counts, nil
}

// FetchSince mengambil semua baris (termasuk tombstone deleted_at) dengan
// updated_at > since dari ketujuh tabel sync, terurut updated_at ASC.
func (s *Store) FetchSince(ctx context.Context, userID string, since time.Time) (model.SyncPush, error) {
	var out model.SyncPush
	var err error
	userID = model.NormalizeUUID(userID)
	if out.Splits, err = s.fetchSplits(ctx, userID, since); err != nil {
		return model.SyncPush{}, err
	}
	if out.WorkoutDays, err = s.fetchWorkoutDays(ctx, userID, since); err != nil {
		return model.SyncPush{}, err
	}
	if out.Exercises, err = s.fetchExercises(ctx, userID, since); err != nil {
		return model.SyncPush{}, err
	}
	if out.WorkoutSessions, err = s.fetchWorkoutSessions(ctx, userID, since); err != nil {
		return model.SyncPush{}, err
	}
	if out.SetLogs, err = s.fetchSetLogs(ctx, userID, since); err != nil {
		return model.SyncPush{}, err
	}
	if out.FoodPresets, err = s.fetchFoodPresets(ctx, userID, since); err != nil {
		return model.SyncPush{}, err
	}
	if out.NutritionLogs, err = s.fetchNutritionLogs(ctx, userID, since); err != nil {
		return model.SyncPush{}, err
	}
	return out, nil
}

// incomingWins memeriksa updated_at baris yang ada di server. Mengunci
// barisnya (FOR UPDATE) di dalam transaksi push agar keputusan LWW tidak
// balapan dengan push lain. Guard pada ON DUPLICATE KEY juga menolak ID milik
// user lain bila ada push paralel. Nama tabel hanya konstanta internal.
func incomingWins(ctx context.Context, q querier, table, id, userID string, incoming time.Time) (bool, error) {
	var existingUserID string
	var existing time.Time
	query := fmt.Sprintf("SELECT user_id, updated_at FROM %s WHERE id = ? FOR UPDATE", table)
	err := q.QueryRowContext(ctx, query, id).Scan(&existingUserID, &existing)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("cek updated_at %s %s: %w", table, id, err)
	}
	if existingUserID != userID {
		return false, fmt.Errorf("%s %s dimiliki user lain", table, id)
	}
	return !incoming.Before(existing), nil
}

// fixSyncTimestamps mengisi timestamp kosong dari client dengan waktu
// server. updated_at kosong tidak pernah menang LWW secara bermakna,
// jadi diisi NOW UTC; created_at kosong mengikuti updated_at.
func fixSyncTimestamps(created, updated *time.Time) {
	if updated.IsZero() {
		*updated = time.Now().UTC()
	}
	if created.IsZero() {
		*created = *updated
	}
}

func upsertSplit(ctx context.Context, q querier, userID string, row *model.Split) (bool, error) {
	row.ID = model.NormalizeUUID(row.ID)
	fixSyncTimestamps(&row.CreatedAt, &row.UpdatedAt)
	metaArg, err := jsonArg(row.Meta, false)
	if err != nil {
		return false, fmt.Errorf("split %s meta: %w", row.ID, err)
	}
	win, err := incomingWins(ctx, q, "splits", row.ID, userID, row.UpdatedAt)
	if err != nil || !win {
		return win, err
	}
	const query = `
INSERT INTO splits (id, user_id, name, color, sort_order, is_active, notes, meta, created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    id = IF(user_id = VALUES(user_id), id, NULL),
    name = VALUES(name), color = VALUES(color), sort_order = VALUES(sort_order),
    is_active = VALUES(is_active), notes = VALUES(notes), meta = VALUES(meta),
    created_at = VALUES(created_at), updated_at = VALUES(updated_at),
    deleted_at = VALUES(deleted_at)`
	_, err = q.ExecContext(ctx, query,
		row.ID, userID, row.Name, strArg(row.Color), row.SortOrder, row.IsActive,
		strArg(row.Notes), metaArg, row.CreatedAt, row.UpdatedAt, timeArg(row.DeletedAt),
	)
	if err != nil {
		return false, fmt.Errorf("upsert split %s: %w", row.ID, err)
	}
	return true, nil
}

func upsertWorkoutDay(ctx context.Context, q querier, userID string, row *model.WorkoutDay) (bool, error) {
	row.ID = model.NormalizeUUID(row.ID)
	row.SplitID = model.NormalizeUUID(row.SplitID)
	fixSyncTimestamps(&row.CreatedAt, &row.UpdatedAt)
	metaArg, err := jsonArg(row.Meta, false)
	if err != nil {
		return false, fmt.Errorf("workout_day %s meta: %w", row.ID, err)
	}
	win, err := incomingWins(ctx, q, "workout_days", row.ID, userID, row.UpdatedAt)
	if err != nil || !win {
		return win, err
	}
	// Kolom active_day_of_week adalah GENERATED COLUMN; jangan diisi manual.
	const query = `
INSERT INTO workout_days (id, user_id, split_id, day_of_week, name, sort_order, meta, created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    id = IF(user_id = VALUES(user_id), id, NULL),
    split_id = VALUES(split_id), day_of_week = VALUES(day_of_week),
    name = VALUES(name), sort_order = VALUES(sort_order), meta = VALUES(meta),
    created_at = VALUES(created_at), updated_at = VALUES(updated_at),
    deleted_at = VALUES(deleted_at)`
	_, err = q.ExecContext(ctx, query,
		row.ID, userID, row.SplitID, intArg(row.DayOfWeek), row.Name, row.SortOrder,
		metaArg, row.CreatedAt, row.UpdatedAt, timeArg(row.DeletedAt),
	)
	if err != nil {
		return false, fmt.Errorf("upsert workout_day %s: %w", row.ID, err)
	}
	return true, nil
}

func upsertExercise(ctx context.Context, q querier, userID string, row *model.Exercise) (bool, error) {
	row.ID = model.NormalizeUUID(row.ID)
	fixSyncTimestamps(&row.CreatedAt, &row.UpdatedAt)
	metaArg, err := jsonArg(row.Meta, false)
	if err != nil {
		return false, fmt.Errorf("exercise %s meta: %w", row.ID, err)
	}
	win, err := incomingWins(ctx, q, "exercises", row.ID, userID, row.UpdatedAt)
	if err != nil || !win {
		return win, err
	}
	const query = `
INSERT INTO exercises (id, user_id, name, muscle_group, equipment, instructions, sort_order, meta, created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    id = IF(user_id = VALUES(user_id), id, NULL),
    name = VALUES(name), muscle_group = VALUES(muscle_group),
    equipment = VALUES(equipment), instructions = VALUES(instructions),
    sort_order = VALUES(sort_order), meta = VALUES(meta),
    created_at = VALUES(created_at), updated_at = VALUES(updated_at),
    deleted_at = VALUES(deleted_at)`
	_, err = q.ExecContext(ctx, query,
		row.ID, userID, row.Name, row.MuscleGroup, strArg(row.Equipment),
		strArg(row.Instructions), row.SortOrder, metaArg,
		row.CreatedAt, row.UpdatedAt, timeArg(row.DeletedAt),
	)
	if err != nil {
		return false, fmt.Errorf("upsert exercise %s: %w", row.ID, err)
	}
	return true, nil
}

func upsertWorkoutSession(ctx context.Context, q querier, userID string, row *model.WorkoutSession) (bool, error) {
	row.ID = model.NormalizeUUID(row.ID)
	normalizeIDPtr(row.WorkoutDayID)
	normalizeIDPtr(row.SplitID)
	fixSyncTimestamps(&row.CreatedAt, &row.UpdatedAt)
	metaArg, err := jsonArg(row.Meta, false)
	if err != nil {
		return false, fmt.Errorf("workout_session %s meta: %w", row.ID, err)
	}
	win, err := incomingWins(ctx, q, "workout_sessions", row.ID, userID, row.UpdatedAt)
	if err != nil || !win {
		return win, err
	}
	const query = `
INSERT INTO workout_sessions
    (id, user_id, workout_day_id, split_id, title, status, started_at, finished_at,
     duration_minutes, notes, meta, created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    id = IF(user_id = VALUES(user_id), id, NULL),
    workout_day_id = VALUES(workout_day_id), split_id = VALUES(split_id),
    title = VALUES(title), status = VALUES(status), started_at = VALUES(started_at),
    finished_at = VALUES(finished_at), duration_minutes = VALUES(duration_minutes),
    notes = VALUES(notes), meta = VALUES(meta), created_at = VALUES(created_at),
    updated_at = VALUES(updated_at), deleted_at = VALUES(deleted_at)`
	_, err = q.ExecContext(ctx, query,
		row.ID, userID, strArg(row.WorkoutDayID), strArg(row.SplitID), strArg(row.Title),
		row.Status, row.StartedAt, timeArg(row.FinishedAt), intArg(row.DurationMinutes),
		strArg(row.Notes), metaArg, row.CreatedAt, row.UpdatedAt, timeArg(row.DeletedAt),
	)
	if err != nil {
		return false, fmt.Errorf("upsert workout_session %s: %w", row.ID, err)
	}
	return true, nil
}

func upsertSetLog(ctx context.Context, q querier, userID string, row *model.SetLog) (bool, error) {
	row.ID = model.NormalizeUUID(row.ID)
	row.WorkoutSessionID = model.NormalizeUUID(row.WorkoutSessionID)
	row.ExerciseID = model.NormalizeUUID(row.ExerciseID)
	fixSyncTimestamps(&row.CreatedAt, &row.UpdatedAt)
	metaArg, err := jsonArg(row.Meta, false)
	if err != nil {
		return false, fmt.Errorf("set_log %s meta: %w", row.ID, err)
	}
	win, err := incomingWins(ctx, q, "set_logs", row.ID, userID, row.UpdatedAt)
	if err != nil || !win {
		return win, err
	}
	// Kolom active_set_number adalah GENERATED COLUMN; jangan diisi manual.
	const query = `
INSERT INTO set_logs
    (id, user_id, workout_session_id, exercise_id, set_number, reps, weight_kg, rpe,
     is_warmup, notes, performed_at, meta, created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    id = IF(user_id = VALUES(user_id), id, NULL),
    workout_session_id = VALUES(workout_session_id), exercise_id = VALUES(exercise_id),
    set_number = VALUES(set_number), reps = VALUES(reps), weight_kg = VALUES(weight_kg),
    rpe = VALUES(rpe), is_warmup = VALUES(is_warmup), notes = VALUES(notes),
    performed_at = VALUES(performed_at), meta = VALUES(meta),
    created_at = VALUES(created_at), updated_at = VALUES(updated_at),
    deleted_at = VALUES(deleted_at)`
	_, err = q.ExecContext(ctx, query,
		row.ID, userID, row.WorkoutSessionID, row.ExerciseID, row.SetNumber,
		intArg(row.Reps), floatArg(row.WeightKg), floatArg(row.RPE),
		row.IsWarmup, strArg(row.Notes), timeArg(row.PerformedAt), metaArg,
		row.CreatedAt, row.UpdatedAt, timeArg(row.DeletedAt),
	)
	if err != nil {
		return false, fmt.Errorf("upsert set_log %s: %w", row.ID, err)
	}
	return true, nil
}

func upsertFoodPreset(ctx context.Context, q querier, userID string, row *model.FoodPreset) (bool, error) {
	row.ID = model.NormalizeUUID(row.ID)
	fixSyncTimestamps(&row.CreatedAt, &row.UpdatedAt)
	metaArg, err := jsonArg(row.Meta, false)
	if err != nil {
		return false, fmt.Errorf("food_preset %s meta: %w", row.ID, err)
	}
	win, err := incomingWins(ctx, q, "food_presets", row.ID, userID, row.UpdatedAt)
	if err != nil || !win {
		return win, err
	}
	const query = `
INSERT INTO food_presets
    (id, user_id, name, category, serving_gram, kalori_kkal, protein_g, karbohidrat_g,
     lemak_g, notes, meta, created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    id = IF(user_id = VALUES(user_id), id, NULL),
    name = VALUES(name), category = VALUES(category),
    serving_gram = VALUES(serving_gram), kalori_kkal = VALUES(kalori_kkal),
    protein_g = VALUES(protein_g), karbohidrat_g = VALUES(karbohidrat_g),
    lemak_g = VALUES(lemak_g), notes = VALUES(notes), meta = VALUES(meta),
    created_at = VALUES(created_at), updated_at = VALUES(updated_at),
    deleted_at = VALUES(deleted_at)`
	_, err = q.ExecContext(ctx, query,
		row.ID, userID, row.Name, strArg(row.Category), floatArg(row.ServingGram),
		row.KaloriKkal, row.ProteinG, row.KarbohidratG, row.LemakG,
		strArg(row.Notes), metaArg, row.CreatedAt, row.UpdatedAt, timeArg(row.DeletedAt),
	)
	if err != nil {
		return false, fmt.Errorf("upsert food_preset %s: %w", row.ID, err)
	}
	return true, nil
}

func upsertNutritionLog(ctx context.Context, q querier, userID string, row *model.NutritionLog) (bool, error) {
	row.ID = model.NormalizeUUID(row.ID)
	normalizeIDPtr(row.PresetID)
	fixSyncTimestamps(&row.CreatedAt, &row.UpdatedAt)
	metaArg, err := jsonArg(row.Meta, false)
	if err != nil {
		return false, fmt.Errorf("nutrition_log %s meta: %w", row.ID, err)
	}
	photoArg, err := jsonArg(row.PhotoAnalysis, true)
	if err != nil {
		return false, fmt.Errorf("nutrition_log %s photo_analysis: %w", row.ID, err)
	}
	win, err := incomingWins(ctx, q, "nutrition_logs", row.ID, userID, row.UpdatedAt)
	if err != nil || !win {
		return win, err
	}
	const query = `
INSERT INTO nutrition_logs
    (id, user_id, logged_at, meal_type, food_name, estimasi_gram, kalori_kkal, protein_g,
     karbohidrat_g, lemak_g, source, preset_id, photo_analysis, notes, meta,
     created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    id = IF(user_id = VALUES(user_id), id, NULL),
    logged_at = VALUES(logged_at), meal_type = VALUES(meal_type),
    food_name = VALUES(food_name), estimasi_gram = VALUES(estimasi_gram),
    kalori_kkal = VALUES(kalori_kkal), protein_g = VALUES(protein_g),
    karbohidrat_g = VALUES(karbohidrat_g), lemak_g = VALUES(lemak_g),
    source = VALUES(source), preset_id = VALUES(preset_id),
    photo_analysis = VALUES(photo_analysis), notes = VALUES(notes),
    meta = VALUES(meta), created_at = VALUES(created_at),
    updated_at = VALUES(updated_at), deleted_at = VALUES(deleted_at)`
	_, err = q.ExecContext(ctx, query,
		row.ID, userID, row.LoggedAt, row.MealType, row.FoodName,
		floatArg(row.EstimasiGram), row.KaloriKkal, row.ProteinG,
		row.KarbohidratG, row.LemakG, row.Source, strArg(row.PresetID),
		photoArg, strArg(row.Notes), metaArg,
		row.CreatedAt, row.UpdatedAt, timeArg(row.DeletedAt),
	)
	if err != nil {
		return false, fmt.Errorf("upsert nutrition_log %s: %w", row.ID, err)
	}
	return true, nil
}

// --- Fetch (pull) ----------------------------------------------------------

func (s *Store) fetchSplits(ctx context.Context, userID string, since time.Time) ([]model.Split, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, color, sort_order, is_active, notes, meta, created_at, updated_at, deleted_at
		 FROM splits WHERE user_id = ? AND updated_at > ? ORDER BY updated_at ASC, id ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("fetch splits: %w", err)
	}
	defer rows.Close()
	out := []model.Split{}
	for rows.Next() {
		var row model.Split
		var color, notes sql.NullString
		var isActive int
		var deleted sql.NullTime
		if err := rows.Scan(&row.ID, &row.Name, &color, &row.SortOrder, &isActive, &notes,
			&row.Meta, &row.CreatedAt, &row.UpdatedAt, &deleted); err != nil {
			return nil, fmt.Errorf("scan split: %w", err)
		}
		row.Color = stringPtr(color)
		row.Notes = stringPtr(notes)
		row.IsActive = isActive != 0
		row.DeletedAt = timePtr(deleted)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fetch splits: %w", err)
	}
	return out, nil
}

func (s *Store) fetchWorkoutDays(ctx context.Context, userID string, since time.Time) ([]model.WorkoutDay, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, split_id, day_of_week, name, sort_order, meta, created_at, updated_at, deleted_at
		 FROM workout_days WHERE user_id = ? AND updated_at > ? ORDER BY updated_at ASC, id ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("fetch workout_days: %w", err)
	}
	defer rows.Close()
	out := []model.WorkoutDay{}
	for rows.Next() {
		var row model.WorkoutDay
		var dayOfWeek sql.NullInt64
		var deleted sql.NullTime
		if err := rows.Scan(&row.ID, &row.SplitID, &dayOfWeek, &row.Name, &row.SortOrder,
			&row.Meta, &row.CreatedAt, &row.UpdatedAt, &deleted); err != nil {
			return nil, fmt.Errorf("scan workout_day: %w", err)
		}
		row.DayOfWeek = intPtr(dayOfWeek)
		row.DeletedAt = timePtr(deleted)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fetch workout_days: %w", err)
	}
	return out, nil
}

func (s *Store) fetchExercises(ctx context.Context, userID string, since time.Time) ([]model.Exercise, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, muscle_group, equipment, instructions, sort_order, meta, created_at, updated_at, deleted_at
		 FROM exercises WHERE user_id = ? AND updated_at > ? ORDER BY updated_at ASC, id ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("fetch exercises: %w", err)
	}
	defer rows.Close()
	out := []model.Exercise{}
	for rows.Next() {
		var row model.Exercise
		var equipment, instructions sql.NullString
		var deleted sql.NullTime
		if err := rows.Scan(&row.ID, &row.Name, &row.MuscleGroup, &equipment, &instructions,
			&row.SortOrder, &row.Meta, &row.CreatedAt, &row.UpdatedAt, &deleted); err != nil {
			return nil, fmt.Errorf("scan exercise: %w", err)
		}
		row.Equipment = stringPtr(equipment)
		row.Instructions = stringPtr(instructions)
		row.DeletedAt = timePtr(deleted)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fetch exercises: %w", err)
	}
	return out, nil
}

func (s *Store) fetchWorkoutSessions(ctx context.Context, userID string, since time.Time) ([]model.WorkoutSession, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workout_day_id, split_id, title, status, started_at, finished_at,
		        duration_minutes, notes, meta, created_at, updated_at, deleted_at
		 FROM workout_sessions WHERE user_id = ? AND updated_at > ? ORDER BY updated_at ASC, id ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("fetch workout_sessions: %w", err)
	}
	defer rows.Close()
	out := []model.WorkoutSession{}
	for rows.Next() {
		var row model.WorkoutSession
		var dayID, splitID, title, notes sql.NullString
		var finished, deleted sql.NullTime
		var duration sql.NullInt64
		if err := rows.Scan(&row.ID, &dayID, &splitID, &title, &row.Status, &row.StartedAt,
			&finished, &duration, &notes, &row.Meta, &row.CreatedAt, &row.UpdatedAt, &deleted); err != nil {
			return nil, fmt.Errorf("scan workout_session: %w", err)
		}
		row.WorkoutDayID = stringPtr(dayID)
		row.SplitID = stringPtr(splitID)
		row.Title = stringPtr(title)
		row.Notes = stringPtr(notes)
		row.FinishedAt = timePtr(finished)
		row.DurationMinutes = intPtr(duration)
		row.DeletedAt = timePtr(deleted)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fetch workout_sessions: %w", err)
	}
	return out, nil
}

func (s *Store) fetchSetLogs(ctx context.Context, userID string, since time.Time) ([]model.SetLog, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workout_session_id, exercise_id, set_number, reps, weight_kg, rpe,
		        is_warmup, notes, performed_at, meta, created_at, updated_at, deleted_at
		 FROM set_logs WHERE user_id = ? AND updated_at > ? ORDER BY updated_at ASC, id ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("fetch set_logs: %w", err)
	}
	defer rows.Close()
	out := []model.SetLog{}
	for rows.Next() {
		var row model.SetLog
		var reps sql.NullInt64
		var weight, rpe sql.NullFloat64
		var isWarmup int
		var notes sql.NullString
		var performed, deleted sql.NullTime
		if err := rows.Scan(&row.ID, &row.WorkoutSessionID, &row.ExerciseID, &row.SetNumber,
			&reps, &weight, &rpe, &isWarmup, &notes, &performed, &row.Meta,
			&row.CreatedAt, &row.UpdatedAt, &deleted); err != nil {
			return nil, fmt.Errorf("scan set_log: %w", err)
		}
		row.Reps = intPtr(reps)
		row.WeightKg = floatPtr(weight)
		row.RPE = floatPtr(rpe)
		row.IsWarmup = isWarmup != 0
		row.Notes = stringPtr(notes)
		row.PerformedAt = timePtr(performed)
		row.DeletedAt = timePtr(deleted)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fetch set_logs: %w", err)
	}
	return out, nil
}

func (s *Store) fetchFoodPresets(ctx context.Context, userID string, since time.Time) ([]model.FoodPreset, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, category, serving_gram, kalori_kkal, protein_g, karbohidrat_g,
		        lemak_g, notes, meta, created_at, updated_at, deleted_at
		 FROM food_presets WHERE user_id = ? AND updated_at > ? ORDER BY updated_at ASC, id ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("fetch food_presets: %w", err)
	}
	defer rows.Close()
	out := []model.FoodPreset{}
	for rows.Next() {
		var row model.FoodPreset
		var category, notes sql.NullString
		var serving sql.NullFloat64
		var deleted sql.NullTime
		if err := rows.Scan(&row.ID, &row.Name, &category, &serving, &row.KaloriKkal,
			&row.ProteinG, &row.KarbohidratG, &row.LemakG, &notes, &row.Meta,
			&row.CreatedAt, &row.UpdatedAt, &deleted); err != nil {
			return nil, fmt.Errorf("scan food_preset: %w", err)
		}
		row.Category = stringPtr(category)
		row.ServingGram = floatPtr(serving)
		row.Notes = stringPtr(notes)
		row.DeletedAt = timePtr(deleted)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fetch food_presets: %w", err)
	}
	return out, nil
}

func (s *Store) fetchNutritionLogs(ctx context.Context, userID string, since time.Time) ([]model.NutritionLog, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, logged_at, meal_type, food_name, estimasi_gram, kalori_kkal, protein_g,
		        karbohidrat_g, lemak_g, source, preset_id, photo_analysis, notes, meta,
		        created_at, updated_at, deleted_at
		 FROM nutrition_logs WHERE user_id = ? AND updated_at > ? ORDER BY updated_at ASC, id ASC`, userID, since)
	if err != nil {
		return nil, fmt.Errorf("fetch nutrition_logs: %w", err)
	}
	defer rows.Close()
	out := []model.NutritionLog{}
	for rows.Next() {
		var row model.NutritionLog
		var estimasi sql.NullFloat64
		var presetID, notes sql.NullString
		var photo sql.NullString
		var deleted sql.NullTime
		if err := rows.Scan(&row.ID, &row.LoggedAt, &row.MealType, &row.FoodName, &estimasi,
			&row.KaloriKkal, &row.ProteinG, &row.KarbohidratG, &row.LemakG, &row.Source,
			&presetID, &photo, &notes, &row.Meta, &row.CreatedAt, &row.UpdatedAt, &deleted); err != nil {
			return nil, fmt.Errorf("scan nutrition_log: %w", err)
		}
		row.EstimasiGram = floatPtr(estimasi)
		row.PresetID = stringPtr(presetID)
		row.Notes = stringPtr(notes)
		if photo.Valid && photo.String != "" {
			row.PhotoAnalysis = json.RawMessage([]byte(photo.String))
		}
		row.DeletedAt = timePtr(deleted)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fetch nutrition_logs: %w", err)
	}
	return out, nil
}
