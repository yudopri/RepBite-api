package model

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// GoogleClaims adalah klaim relevan dari Google ID token yang sudah
// terverifikasi (didapat lewat google.golang.org/api/idtoken.Validate).
type GoogleClaims struct {
	Email      string
	Subject    string // claim "sub", unik per akun Google
	Name       string
	PictureURL string
}

// UserUpsert adalah data user yang di-UPSERT saat login.
type UserUpsert struct {
	Email       string // wajib lowercase
	GoogleSub   string
	DisplayName string
	AvatarURL   string
}

// UserSession adalah baris user_sessions. TokenHash adalah SHA-256 dari
// session_token asli; token mentah tidak pernah menyentuh database.
type UserSession struct {
	ID         string
	UserID     string
	Email      string
	ExpiresAt  time.Time
	CreatedAt  time.Time
	LastUsedAt time.Time
}

// NewSession adalah parameter pembuatan sesi baru.
type NewSession struct {
	UserID    string
	Email     string
	TokenHash string
	ExpiresAt time.Time
	UserAgent string
	IPAddress string
}

// HashSessionToken mengubah session_token mentah menjadi hash hex yang
// disimpan di database. Dipakai konsisten oleh auth service (membuat)
// dan session middleware (mencari), jadi perubahan format cukup di sini.
func HashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
