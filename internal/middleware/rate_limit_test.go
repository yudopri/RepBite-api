package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDailyLimiterAllowUpToLimitPerKey(t *testing.T) {
	limiter := NewDailyLimiter(2)
	if !limiter.allow("email:a@example.com") || !limiter.allow("email:a@example.com") {
		t.Fatal("dua request pertama harus lolos (limit 2)")
	}
	if limiter.allow("email:a@example.com") {
		t.Fatal("request ketiga harus ditolak")
	}
	if !limiter.allow("email:b@example.com") {
		t.Fatal("key lain tidak boleh terpengaruh")
	}
}

func TestDailyLimiterHandlerReturns429(t *testing.T) {
	limiter := NewDailyLimiter(1)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := limiter.Handler(next)

	newRequest := func() (*httptest.ResponseRecorder, *http.Request) {
		req := httptest.NewRequest(http.MethodPost, "/api/nutrition/analyze-photo", nil)
		// Pasang identitas seperti yang dilakukan SessionMiddleware.
		req = req.WithContext(withSession(req.Context(), SessionInfo{Email: "a@example.com"}))
		return httptest.NewRecorder(), req
	}

	rec1, req1 := newRequest()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("request pertama: status = %d, mau 200", rec1.Code)
	}

	rec2, req2 := newRequest()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("request kedua: status = %d, mau 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatal("respons 429 harus menyertakan header Retry-After")
	}
}

func TestDailyLimiterZeroMeansDisabled(t *testing.T) {
	limiter := NewDailyLimiter(0)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		limiter.Handler(next).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/nutrition/analyze-photo", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("limit 0 harus menonaktifkan limiter, request %d status = %d", i, rec.Code)
		}
	}
}
