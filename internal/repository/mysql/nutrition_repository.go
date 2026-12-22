package mysql

import (
	"context"
	"fmt"
	"time"

	"gymrat/internal/model"
)

// CreateNutritionLogs menyimpan hasil analisis foto sebagai baris-baris
// nutrition_logs dalam satu transaksi (semua item masuk, atau tidak sama
// sekali). Foto mentah tidak ikut disimpan di sini.
func (s *Store) CreateNutritionLogs(ctx context.Context, userID string, logs []model.NutritionLog) error {
	if len(logs) == 0 {
		return fmt.Errorf("tidak ada nutrition log untuk disimpan")
	}
	userID = model.NormalizeUUID(userID)
	now := time.Now().UTC()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin insert nutrition_logs: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const q = `
INSERT INTO nutrition_logs
    (id, user_id, logged_at, meal_type, food_name, estimasi_gram, kalori_kkal, protein_g,
     karbohidrat_g, lemak_g, source, preset_id, photo_analysis, notes, meta,
     created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	for i := range logs {
		log := logs[i]
		log.ID = model.NormalizeUUID(log.ID)
		normalizeIDPtr(log.PresetID)
		if log.CreatedAt.IsZero() {
			log.CreatedAt = now
		}
		if log.UpdatedAt.IsZero() {
			log.UpdatedAt = now
		}
		photoArg, err := jsonArg(log.PhotoAnalysis, true)
		if err != nil {
			return fmt.Errorf("nutrition log %s photo_analysis: %w", log.ID, err)
		}
		metaArg, err := jsonArg(log.Meta, false)
		if err != nil {
			return fmt.Errorf("nutrition log %s meta: %w", log.ID, err)
		}
		if _, err := tx.ExecContext(ctx, q,
			log.ID, userID, log.LoggedAt, log.MealType, log.FoodName,
			floatArg(log.EstimasiGram), log.KaloriKkal, log.ProteinG,
			log.KarbohidratG, log.LemakG, log.Source, strArg(log.PresetID),
			photoArg, strArg(log.Notes), metaArg,
			log.CreatedAt, log.UpdatedAt, timeArg(log.DeletedAt),
		); err != nil {
			return fmt.Errorf("insert nutrition_log %s: %w", log.ID, err)
		}
		logs[i] = log
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit insert nutrition_logs: %w", err)
	}
	return nil
}
