// Package mysql adalah implementasi repository di atas database/sql +
// driver github.com/go-sql-driver/mysql. Satu Store dipakai bersama oleh
// semua repository method (user/session, sync, nutrisi).
package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"gymrat/internal/model"

	_ "github.com/go-sql-driver/mysql"
)

// Store membungkus connection pool database/sql.
type Store struct {
	db *sql.DB
}

// NewStore membuat Store dari pool yang sudah dibuka.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// DB mengembalikan pool asli (untuk health-check ping di main).
func (s *Store) DB() *sql.DB {
	return s.db
}

// Open membuka pool MySQL dari DSN dan memverifikasi koneksi dengan PING.
func Open(ctx context.Context, dsn string, maxOpen, maxIdle int, maxLifetime time.Duration) (*Store, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("sql.Open mysql: %w", err)
	}
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxIdle)
	db.SetConnMaxLifetime(maxLifetime)
	db.SetConnMaxIdleTime(5 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping mysql: %w", err)
	}
	return NewStore(db), nil
}

// --- Helper konversi argumen SQL ------------------------------------------
// Pointer nil dari DTO diubah menjadi NULL SQL yang sebenarnya (bukan
// typed-nil pointer yang bisa lolos sebagai nilai aneh di driver).

func strArg(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func intArg(i *int) any {
	if i == nil {
		return nil
	}
	return *i
}

func floatArg(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}

func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}

// emptyToNilArg mengubah string kosong menjadi NULL (untuk klaim Google
// opsional yang tidak selalu tersedia di semua token).
func emptyToNilArg(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// jsonArg memvalidasi payload JSON dari client. RawMessage kosong berarti
// "tidak dikirim": untuk kolom NOT NULL diisi '{}', untuk kolom nullable
// diisi NULL. JSON tidak valid ditolak di sini, bukan oleh MySQL.
func jsonArg(raw json.RawMessage, allowNull bool) (any, error) {
	if len(raw) == 0 {
		if allowNull {
			return nil, nil
		}
		return "{}", nil
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("payload JSON tidak valid")
	}
	return string(raw), nil
}

// --- Helper konversi hasil scan -------------------------------------------

func timePtr(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}

func stringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func intPtr(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	i := int(v.Int64)
	return &i
}

func floatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

// trimRunes memotong string berdasarkan jumlah rune (bukan byte) agar
// tidak merusak karakter UTF-8 di tengah jalan.
func trimRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// normalizeIDPtr menormalkan FK nullable ke lowercase (kontrak ascii_bin).
func normalizeIDPtr(s *string) {
	if s != nil {
		*s = model.NormalizeUUID(*s)
	}
}
