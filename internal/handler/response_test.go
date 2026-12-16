package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientIPPrefersLastForwardedFor(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/sync/pull", nil)
	// Client menyuntik XFF palsu di awal; Nginx menambahkan IP asli di akhir.
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 5.6.7.8")
	req.RemoteAddr = "9.9.9.9:1234"
	if got := clientIP(req); got != "5.6.7.8" {
		t.Fatalf("clientIP = %q, mau 5.6.7.8 (elemen terakhir dari Nginx)", got)
	}
}

func TestClientIPFallsBackToRemoteAddr(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/sync/pull", nil)
	req.RemoteAddr = "9.9.9.9:1234"
	if got := clientIP(req); got != "9.9.9.9" {
		t.Fatalf("clientIP = %q, mau 9.9.9.9", got)
	}
}
