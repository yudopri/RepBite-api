package handler

import (
	"testing"
	"time"

	"gymrat/internal/model"
)

func TestNormalizeAndValidateSyncPushValid(t *testing.T) {
	now := time.Now().UTC()
	data := model.SyncPush{
		Splits: []model.Split{{
			ID:        "AAAABBBB-CCCC-DDDD-EEEE-FFFFFFFFFFFF", // uppercase harus dinormalkan
			Name:      "Push Pull Legs",
			CreatedAt: now,
			UpdatedAt: now,
		}},
	}
	if err := normalizeAndValidateSyncPush(&data); err != nil {
		t.Fatalf("payload valid ditolak: %v", err)
	}
	if data.Splits[0].ID != "aaaabbbb-cccc-dddd-eeee-ffffffffffff" {
		t.Fatalf("UUID tidak dinormalkan ke lowercase: %q", data.Splits[0].ID)
	}
}

func TestNormalizeAndValidateSyncPushRejectsInvalid(t *testing.T) {
	now := time.Now().UTC()
	cases := map[string]model.SyncPush{
		"id bukan UUID": {Splits: []model.Split{{
			ID: "bukan-uuid", Name: "X", CreatedAt: now, UpdatedAt: now,
		}}},
		"updated_at kosong": {Splits: []model.Split{{
			ID: "11111111-1111-1111-1111-111111111111", Name: "X",
		}}},
		"nama kosong": {Splits: []model.Split{{
			ID: "11111111-1111-1111-1111-111111111111", Name: "  ", CreatedAt: now, UpdatedAt: now,
		}}},
		"meal_type tidak dikenal": {NutritionLogs: []model.NutritionLog{{
			ID: "11111111-1111-1111-1111-111111111111", LoggedAt: now,
			MealType: "sarapan", FoodName: "nasi", Source: "manual",
			CreatedAt: now, UpdatedAt: now,
		}}},
		"set_number nol": {SetLogs: []model.SetLog{{
			ID:               "11111111-1111-1111-1111-111111111111",
			WorkoutSessionID: "22222222-2222-2222-2222-222222222222",
			ExerciseID:       "33333333-3333-3333-3333-333333333333",
			SetNumber:        0, CreatedAt: now, UpdatedAt: now,
		}}},
	}
	for name, data := range cases {
		if err := normalizeAndValidateSyncPush(&data); err == nil {
			t.Errorf("%s: seharusnya ditolak, tapi lolos validasi", name)
		}
	}
}
