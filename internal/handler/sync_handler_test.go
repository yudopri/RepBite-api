package handler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gymrat/internal/middleware"
	"gymrat/internal/model"
)

type sessionStoreStub struct {
	session model.UserSession
}

func (s sessionStoreStub) FindActiveSessionByTokenHash(context.Context, string) (model.UserSession, bool, error) {
	return s.session, true, nil
}

func (sessionStoreStub) ExtendSession(context.Context, string, time.Time, time.Time) (bool, error) {
	return true, nil
}

type syncStoreStub struct {
	pushUserID string
	pullUserID string
}

func (s *syncStoreStub) Push(_ context.Context, userID string, _ model.SyncPush) (map[string]int, error) {
	s.pushUserID = userID
	return map[string]int{}, nil
}

func (s *syncStoreStub) FetchSince(_ context.Context, userID string, _ time.Time) (model.SyncPush, error) {
	s.pullUserID = userID
	return model.SyncPush{}, nil
}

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

func TestSyncEndpointsUseUserIDFromSession(t *testing.T) {
	const userID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	store := &syncStoreStub{}
	handler := NewSyncHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	middlewareHandler := middleware.NewSessionMiddleware(sessionStoreStub{
		session: model.UserSession{
			ID:        "session-id",
			UserID:    userID,
			Email:     "user@example.com",
			ExpiresAt: time.Now().Add(time.Hour),
		},
	}, time.Hour).Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/push":
			handler.Push(w, r)
		case "/pull":
			handler.Pull(w, r)
		}
	}))

	pushReq := httptest.NewRequest(http.MethodPost, "/push", strings.NewReader(`{}`))
	pushReq.Header.Set("Authorization", "Bearer test-session-token")
	pushResp := httptest.NewRecorder()
	middlewareHandler.ServeHTTP(pushResp, pushReq)
	if pushResp.Code != http.StatusOK {
		t.Fatalf("push status = %d, want %d", pushResp.Code, http.StatusOK)
	}
	if store.pushUserID != userID {
		t.Fatalf("push userID = %q, want session userID %q", store.pushUserID, userID)
	}

	pullReq := httptest.NewRequest(http.MethodGet, "/pull", nil)
	pullReq.Header.Set("Authorization", "Bearer test-session-token")
	pullResp := httptest.NewRecorder()
	middlewareHandler.ServeHTTP(pullResp, pullReq)
	if pullResp.Code != http.StatusOK {
		t.Fatalf("pull status = %d, want %d", pullResp.Code, http.StatusOK)
	}
	if store.pullUserID != userID {
		t.Fatalf("pull userID = %q, want session userID %q", store.pullUserID, userID)
	}
}
