// Package config memuat seluruh konfigurasi aplikasi dari environment variable.
//
// Di production (Ubuntu VPS) variabel diisi oleh systemd lewat
// EnvironmentFile=/opt/gymrat/.env. Saat development lokal, file .env di
// working directory dibaca sebagai fallback (variabel yang sudah ada di
// environment OS selalu menang dan tidak ditimpa).
package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config adalah konfigurasi aplikasi yang sudah divalidasi.
type Config struct {
	// Server
	Env          string
	Host         string
	Port         string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	LogLevel     string

	// Database MySQL (DSN go-sql-driver/mysql)
	MySQLDSN          string
	DBMaxOpenConns    int
	DBMaxIdleConns    int
	DBConnMaxLifetime time.Duration

	// Autentikasi Google + whitelist
	GoogleClientID string
	AllowedEmail   string // selalu disimpan lowercase
	SessionTTL     time.Duration

	// Google Gemini Developer API
	GeminiAPIKey  string
	GeminiModel   string
	GeminiTimeout time.Duration

	// Batas upload foto & kuota analisis foto harian
	MaxPhotoBytes    int64
	GeminiDailyLimit int
}

// Load membaca konfigurasi dari environment (setelah memuat .env lokal bila ada).
func Load() (*Config, error) {
	loadDotEnv(".env")

	cfg := &Config{
		Env:      getString("APP_ENV", "development"),
		Host:     getString("APP_HOST", "127.0.0.1"),
		Port:     getString("APP_PORT", "8080"),
		LogLevel: getString("LOG_LEVEL", "info"),
	}

	var err error
	if cfg.ReadTimeout, err = getDuration("SERVER_READ_TIMEOUT", 15*time.Second); err != nil {
		return nil, fmt.Errorf("SERVER_READ_TIMEOUT: %w", err)
	}
	if cfg.WriteTimeout, err = getDuration("SERVER_WRITE_TIMEOUT", 60*time.Second); err != nil {
		return nil, fmt.Errorf("SERVER_WRITE_TIMEOUT: %w", err)
	}
	if cfg.IdleTimeout, err = getDuration("SERVER_IDLE_TIMEOUT", 60*time.Second); err != nil {
		return nil, fmt.Errorf("SERVER_IDLE_TIMEOUT: %w", err)
	}

	cfg.MySQLDSN = getString("MYSQL_DSN", "")
	if cfg.DBMaxOpenConns, err = getInt("DB_MAX_OPEN_CONNS", 10); err != nil {
		return nil, fmt.Errorf("DB_MAX_OPEN_CONNS: %w", err)
	}
	if cfg.DBMaxIdleConns, err = getInt("DB_MAX_IDLE_CONNS", 2); err != nil {
		return nil, fmt.Errorf("DB_MAX_IDLE_CONNS: %w", err)
	}
	if cfg.DBConnMaxLifetime, err = getDuration("DB_CONN_MAX_LIFETIME", 30*time.Minute); err != nil {
		return nil, fmt.Errorf("DB_CONN_MAX_LIFETIME: %w", err)
	}

	cfg.GoogleClientID = getString("GOOGLE_CLIENT_ID", "")
	cfg.AllowedEmail = strings.ToLower(strings.TrimSpace(getString("ALLOWED_EMAIL", "")))
	sessionDays, err := getInt("SESSION_TTL_DAYS", 7)
	if err != nil {
		return nil, fmt.Errorf("SESSION_TTL_DAYS: %w", err)
	}
	if sessionDays <= 0 {
		return nil, fmt.Errorf("SESSION_TTL_DAYS harus bilangan positif, dapat %d", sessionDays)
	}
	cfg.SessionTTL = time.Duration(sessionDays) * 24 * time.Hour

	cfg.GeminiAPIKey = getString("GEMINI_API_KEY", "")
	cfg.GeminiModel = getString("GEMINI_MODEL", "gemini-3.8-flash")
	if cfg.GeminiTimeout, err = getDuration("GEMINI_TIMEOUT", 50*time.Second); err != nil {
		return nil, fmt.Errorf("GEMINI_TIMEOUT: %w", err)
	}

	if cfg.MaxPhotoBytes, err = getInt64("MAX_PHOTO_BYTES", 2<<20); err != nil {
		return nil, fmt.Errorf("MAX_PHOTO_BYTES: %w", err)
	}
	if cfg.MaxPhotoBytes <= 0 {
		return nil, fmt.Errorf("MAX_PHOTO_BYTES harus positif, dapat %d", cfg.MaxPhotoBytes)
	}
	if cfg.GeminiDailyLimit, err = getInt("GEMINI_DAILY_LIMIT", 20); err != nil {
		return nil, fmt.Errorf("GEMINI_DAILY_LIMIT: %w", err)
	}
	if cfg.GeminiDailyLimit < 0 {
		return nil, fmt.Errorf("GEMINI_DAILY_LIMIT tidak boleh negatif, dapat %d", cfg.GeminiDailyLimit)
	}

	// Validasi field wajib: aplikasi tidak boleh start dengan secret kosong
	// (gagal diam-diam = login/AI rusak tanpa pesan yang jelas).
	var missing []string
	if cfg.MySQLDSN == "" {
		missing = append(missing, "MYSQL_DSN")
	}
	if cfg.GoogleClientID == "" {
		missing = append(missing, "GOOGLE_CLIENT_ID")
	}
	if cfg.AllowedEmail == "" {
		missing = append(missing, "ALLOWED_EMAIL")
	}
	if cfg.GeminiAPIKey == "" {
		missing = append(missing, "GEMINI_API_KEY")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("environment variable wajib belum diisi: %s", strings.Join(missing, ", "))
	}
	if !strings.Contains(cfg.AllowedEmail, "@") {
		return nil, fmt.Errorf("ALLOWED_EMAIL tidak terlihat seperti email: %q", cfg.AllowedEmail)
	}
	port, err := strconv.Atoi(cfg.Port)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("APP_PORT harus angka 1-65535, dapat %q", cfg.Port)
	}

	return cfg, nil
}

func getString(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func getInt(key string, def int) (int, error) {
	raw := getString(key, "")
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, err
	}
	return v, nil
}

func getInt64(key string, def int64) (int64, error) {
	raw := getString(key, "")
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, err
	}
	return v, nil
}

func getDuration(key string, def time.Duration) (time.Duration, error) {
	raw := getString(key, "")
	if raw == "" {
		return def, nil
	}
	return time.ParseDuration(strings.TrimSpace(raw))
}

// loadDotEnv membaca file .env sederhana (satu KEY=VALUE per baris) tanpa
// menimpa variabel yang sudah ada di environment proses. Nilai tidak pernah
// di-log. Kegagalan membuka file bukan error (di production systemd yang
// mengisi environment, file .env mungkin tidak berada di working directory).
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, value)
		}
	}
}
