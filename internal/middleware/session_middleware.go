// Package middleware berisi sliding-session auth, daily rate limiter
// untuk endpoint analisis foto, dan request logging.
package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"gymrat/internal/model"
)

// SessionInfo dibawa lewat request context ke handler di belakang
// SessionMiddleware. Handler tidak boleh mempercayai identitas dari
// body/query; sumber kebenaran user hanya dari sini.
type SessionInfo struct {
	UserID    string
	Email     string
	SessionID string
	ExpiresAt time.Time // batas baru setelah perpanjangan
}

type sessionContextKey struct{}

// SessionFromContext mengambil SessionInfo yang dipasang middleware.
func SessionFromContext(ctx context.Context) (SessionInfo, bool) {
	info, ok := ctx.Value(sessionContextKey{}).(SessionInfo)
	return info, ok
}

func withSession(ctx context.Context, info SessionInfo) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, info)
}

// SessionStore adalah kebutuhan middleware dari repository.
type SessionStore interface {
	FindActiveSessionByTokenHash(ctx context.Context, tokenHash string) (model.UserSession, bool, error)
	ExtendSession(ctx context.Context, sessionID string, now, expiresAt time.Time) (bool, error)
}

// SessionMiddleware menegakkan sliding session 7 hari:
//
//   - Header wajib: Authorization: Bearer <session_token>
//   - Token di-hash SHA-256 lalu dicari di user_sessions. Tidak ditemukan,
//     sudah di-revoke, atau expires_at <= NOW() -> 401.
//   - Token valid -> expires_at diperpanjang NOW()+TTL dan last_used_at
//     diperbarui di database, header X-Session-Extended: true ditambahkan,
//     lalu request diteruskan dengan SessionInfo di context.
type SessionMiddleware struct {
	store SessionStore
	ttl   time.Duration
}

func NewSessionMiddleware(store SessionStore, ttl time.Duration) *SessionMiddleware {
	return &SessionMiddleware{store: store, ttl: ttl}
}

func (m *SessionMiddleware) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Token sesi tidak ada atau format Authorization salah.")
			return
		}

		now := time.Now().UTC()
		sess, found, err := m.store.FindActiveSessionByTokenHash(r.Context(), model.HashSessionToken(token))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Gagal memeriksa sesi.")
			return
		}
		if !found || !sess.ExpiresAt.After(now) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Sesi tidak valid atau sudah kedaluwarsa. Silakan login ulang.")
			return
		}

		expiresAt := now.Add(m.ttl)
		extended, err := m.store.ExtendSession(r.Context(), sess.ID, now, expiresAt)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Gagal memperpanjang sesi.")
			return
		}
		if !extended {
			// Baris berubah di antara cek dan update (mis. baru di-revoke).
			writeError(w, http.StatusUnauthorized, "unauthorized", "Sesi tidak valid atau sudah kedaluwarsa. Silakan login ulang.")
			return
		}

		w.Header().Set("X-Session-Extended", "true")
		w.Header().Set("X-Session-Expires-At", expiresAt.Format(time.RFC3339))

		info := SessionInfo{
			UserID:    sess.UserID,
			Email:     sess.Email,
			SessionID: sess.ID,
			ExpiresAt: expiresAt,
		}
		next.ServeHTTP(w, r.WithContext(withSession(r.Context(), info)))
	})
}

// bearerToken mem-parsing header "Authorization: Bearer <token>".
func bearerToken(r *http.Request) (string, bool) {
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	return token, token != ""
}

// writeError menulis error JSON konsisten untuk seluruh middleware:
// {"error":"<code>","message":"<pesan untuk pengguna>"}.
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "message": message})
}
