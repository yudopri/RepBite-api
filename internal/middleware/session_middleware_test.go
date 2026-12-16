package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gymrat/internal/model"
)

type fakeSessionStore struct {
	sess         model.UserSession
	found        bool
	extended     bool
	extendCalled bool
	gotHash      string
}

func (f *fakeSessionStore) FindActiveSessionByTokenHash(ctx context.Context, tokenHash string) (model.UserSession, bool, error) {
	f.gotHash = tokenHash
	return f.sess, f.found, nil
}

func (f *fakeSessionStore) ExtendSession(ctx context.Context, sessionID string, now, expiresAt time.Time) (bool, error) {
	f.extendCalled = true
	return f.extended, nil
}

func TestSessionMiddlewareRejectsMissingToken(t *testing.T) {
	mw := NewSessionMiddleware(&fakeSessionStore{}, 7*24*time.Hour)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next tidak boleh dipanggil tanpa token")
	})
	rec := httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sync/pull", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, mau 401", rec.Code)
	}
}

func TestSessionMiddlewareRejectsExpired(t *testing.T) {
	store := &fakeSessionStore{
		found: true,
		sess: model.UserSession{
			ID:        "sess-1",
			Email:     "a@example.com",
			ExpiresAt: time.Now().UTC().Add(-time.Hour), // sudah kedaluwarsa
		},
	}
	mw := NewSessionMiddleware(store, 7*24*time.Hour)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next tidak boleh dipanggil untuk sesi kedaluwarsa")
	})
	req := httptest.NewRequest(http.MethodGet, "/api/sync/pull", nil)
	req.Header.Set("Authorization", "Bearer token-apa-saja")
	rec := httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, mau 401", rec.Code)
	}
	if store.extendCalled {
		t.Fatal("sesi kedaluwarsa tidak boleh diperpanjang")
	}
}

func TestSessionMiddlewareExtendsValidSession(t *testing.T) {
	store := &fakeSessionStore{
		found:    true,
		extended: true,
		sess: model.UserSession{
			ID:        "sess-1",
			UserID:    "user-1",
			Email:     "a@example.com",
			ExpiresAt: time.Now().UTC().Add(3 * 24 * time.Hour),
		},
	}
	mw := NewSessionMiddleware(store, 7*24*time.Hour)
	var gotEmail string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info, ok := SessionFromContext(r.Context())
		if !ok {
			t.Error("SessionInfo tidak terpasang di context")
			return
		}
		gotEmail = info.Email
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/sync/pull", nil)
	req.Header.Set("Authorization", "Bearer token-rahasia-123")
	rec := httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, mau 200", rec.Code)
	}
	if gotEmail != "a@example.com" {
		t.Fatalf("email di context = %q, mau a@example.com", gotEmail)
	}
	if store.gotHash != model.HashSessionToken("token-rahasia-123") {
		t.Fatalf("lookup harus memakai SHA-256 token, dapat %q", store.gotHash)
	}
	if !store.extendCalled {
		t.Fatal("sesi valid harus diperpanjang")
	}
	if rec.Header().Get("X-Session-Extended") != "true" {
		t.Fatalf("header X-Session-Extended = %q, mau \"true\"", rec.Header().Get("X-Session-Extended"))
	}
	if rec.Header().Get("X-Session-Expires-At") == "" {
		t.Fatal("header X-Session-Expires-At harus terisi")
	}
}
