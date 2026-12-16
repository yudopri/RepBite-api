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
func (s *Store) CreateNutritionLogs(ctx context.Context, logs []model.NutritionLog) error {
	if len(logs) == 0 {
		return fmt.Errorf("tidak ada nutrition log untuk disimpan")
	}
	now := time.Now().UTC()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin insert nutrition_logs: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const q = `
INSERT INTO nutrition_logs
    (id, logged_at, meal_type, food_name, estimasi_gram, kalori_kkal, protein_g,
     karbohidrat_g, lemak_g, source, preset_id, photo_analysis, notes, meta,
     created_at, updated_at, deleted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    logged_at = VALUES(logged_at), meal_type = VALUES(meal_type),
    food_name = VALUES(food_name), estimasi_gram = VALUES(estimasi_gram),
    kalori_kkal = VALUES(kalori_kkal), protein_g = VALUES(protein_g),
    karbohidrat_g = VALUES(karbohidrat_g), lemak_g = VALUES(lemak_g),
    source = VALUES(source), preset_id = VALUES(preset_id),
    photo_analysis = VALUES(photo_analysis), notes = VALUES(notes),
    meta = VALUES(meta), updated_at = VALUES(updated_at),
    deleted_at = VALUES(deleted_at)`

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
			log.ID, log.LoggedAt, log.MealType, log.FoodName,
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
