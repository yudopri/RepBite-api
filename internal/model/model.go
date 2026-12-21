// Package model berisi struct entitas tabel gym/nutrisi, DTO API, dan
// tipe hasil analisis Gemini. Nama JSON di sini adalah kontrak resmi
// antara server dan aplikasi mobile (jangan diubah tanpa koordinasi).
package model

import (
	"encoding/json"
	"time"
)

// --- Entitas gym -----------------------------------------------------------

type Split struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Color     *string         `json:"color"`
	SortOrder int             `json:"sort_order"`
	IsActive  bool            `json:"is_active"`
	Notes     *string         `json:"notes"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	DeletedAt *time.Time      `json:"deleted_at"`
}

type WorkoutDay struct {
	ID        string          `json:"id"`
	SplitID   string          `json:"split_id"`
	DayOfWeek *int            `json:"day_of_week"` // ISO 1=Senin .. 7=Minggu, null = hari bebas
	Name      string          `json:"name"`
	SortOrder int             `json:"sort_order"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	DeletedAt *time.Time      `json:"deleted_at"`
}

type Exercise struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	MuscleGroup  string          `json:"muscle_group"`
	Equipment    *string         `json:"equipment"`
	Instructions *string         `json:"instructions"`
	SortOrder    int             `json:"sort_order"`
	Meta         json.RawMessage `json:"meta,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	DeletedAt    *time.Time      `json:"deleted_at"`
}

type WorkoutSession struct {
	ID              string          `json:"id"`
	WorkoutDayID    *string         `json:"workout_day_id"`
	SplitID         *string         `json:"split_id"`
	Title           *string         `json:"title"`
	Status          string          `json:"status"` // in_progress | completed | abandoned
	StartedAt       time.Time       `json:"started_at"`
	FinishedAt      *time.Time      `json:"finished_at"`
	DurationMinutes *int            `json:"duration_minutes"`
	Notes           *string         `json:"notes"`
	Meta            json.RawMessage `json:"meta,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	DeletedAt       *time.Time      `json:"deleted_at"`
}

type SetLog struct {
	ID               string          `json:"id"`
	WorkoutSessionID string          `json:"workout_session_id"`
	ExerciseID       string          `json:"exercise_id"`
	SetNumber        int             `json:"set_number"`
	Reps             *int            `json:"reps"`
	WeightKg         *float64        `json:"weight_kg"`
	RPE              *float64        `json:"rpe"`
	IsWarmup         bool            `json:"is_warmup"`
	Notes            *string         `json:"notes"`
	PerformedAt      *time.Time      `json:"performed_at"`
	Meta             json.RawMessage `json:"meta,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
	DeletedAt        *time.Time      `json:"deleted_at"`
}

// --- Entitas nutrisi -------------------------------------------------------

type FoodPreset struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Category     *string         `json:"category"`
	ServingGram  *float64        `json:"serving_gram"`
	KaloriKkal   float64         `json:"kalori_kkal"`
	ProteinG     float64         `json:"protein_g"`
	KarbohidratG float64         `json:"karbohidrat_g"`
	LemakG       float64         `json:"lemak_g"`
	Notes        *string         `json:"notes"`
	Meta         json.RawMessage `json:"meta,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	DeletedAt    *time.Time      `json:"deleted_at"`
}

type NutritionLog struct {
	ID            string          `json:"id"`
	LoggedAt      time.Time       `json:"logged_at"`
	MealType      string          `json:"meal_type"` // breakfast | lunch | dinner | snack
	FoodName      string          `json:"food_name"`
	EstimasiGram  *float64        `json:"estimasi_gram"`
	KaloriKkal    float64         `json:"kalori_kkal"`
	ProteinG      float64         `json:"protein_g"`
	KarbohidratG  float64         `json:"karbohidrat_g"`
	LemakG        float64         `json:"lemak_g"`
	Source        string          `json:"source"` // manual | photo_ai | preset
	PresetID      *string         `json:"preset_id"`
	PhotoAnalysis json.RawMessage `json:"photo_analysis,omitempty"`
	Notes         *string         `json:"notes"`
	Meta          json.RawMessage `json:"meta,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	DeletedAt     *time.Time      `json:"deleted_at"`
}

// --- DTO autentikasi -------------------------------------------------------

type GoogleLoginRequest struct {
	IDToken string `json:"id_token"`
}

// GoogleLoginUser adalah profil user yang dikembalikan saat login agar
// client bisa menyimpan user id lokal tanpa request tambahan.
type GoogleLoginUser struct {
	ID         string `json:"id"`
	Email      string `json:"email,omitempty"`
	Name       string `json:"name,omitempty"`
	PictureURL string `json:"picture_url,omitempty"`
}

type GoogleLoginResponse struct {
	SessionToken string          `json:"session_token"`
	ExpiresAt    time.Time       `json:"expires_at"`
	User         GoogleLoginUser `json:"user"`
}

// --- DTO sync --------------------------------------------------------------

// SyncPush adalah payload batch POST /api/sync/push. Semua field opsional:
// client hanya mengirim tabel yang berubah sejak sync terakhir.
type SyncPush struct {
	Splits          []Split          `json:"splits,omitempty"`
	WorkoutDays     []WorkoutDay     `json:"workout_days,omitempty"`
	Exercises       []Exercise       `json:"exercises,omitempty"`
	WorkoutSessions []WorkoutSession `json:"workout_sessions,omitempty"`
	SetLogs         []SetLog         `json:"set_logs,omitempty"`
	FoodPresets     []FoodPreset     `json:"food_presets,omitempty"`
	NutritionLogs   []NutritionLog   `json:"nutrition_logs,omitempty"`
}

// SyncPushResponse memberi tahu client berapa baris yang benar-benar
// diterapkan per tabel (baris yang kalah Last-Writer-Wins tidak dihitung).
type SyncPushResponse struct {
	Accepted   map[string]int `json:"accepted"`
	ServerTime time.Time      `json:"server_time"`
}

// SyncPullResponse adalah respons GET /api/sync/pull. Field SyncPush
// tertanam (promoted) sehingga JSON-nya berisi ketujuh array tabel persis
// seperti payload push, plus server_time sebagai watermark sync berikutnya.
type SyncPullResponse struct {
	ServerTime time.Time `json:"server_time"`
	SyncPush
}

// --- DTO hasil analisis Gemini ---------------------------------------------

type GeminiItem struct {
	NamaMakanan  string  `json:"nama_makanan"`
	EstimasiGram float64 `json:"estimasi_gram"`
	KaloriKkal   float64 `json:"kalori_kkal"`
	ProteinG     float64 `json:"protein_g"`
	KarbohidratG float64 `json:"karbohidrat_g"`
	LemakG       float64 `json:"lemak_g"`
}

type GeminiTotal struct {
	EstimasiGram float64 `json:"estimasi_gram"`
	KaloriKkal   float64 `json:"kalori_kkal"`
	ProteinG     float64 `json:"protein_g"`
	KarbohidratG float64 `json:"karbohidrat_g"`
	LemakG       float64 `json:"lemak_g"`
}

// GeminiAnalysis adalah JSON murni yang dipaksa dari model Gemini:
// daftar item makanan terdeteksi beserta total nutrisinya.
type GeminiAnalysis struct {
	Items []GeminiItem `json:"items"`
	Total GeminiTotal  `json:"total"`
}

// AnalyzePhotoResponse adalah respons POST /api/nutrition/analyze-photo:
// logs adalah baris nutrition_logs yang baru dibuat (satu per item),
// items/total adalah hasil mentah Gemini untuk ditampilkan begitu saja.
type AnalyzePhotoResponse struct {
	Logs  []NutritionLog `json:"logs"`
	Items []GeminiItem   `json:"items"`
	Total GeminiTotal    `json:"total"`
}
