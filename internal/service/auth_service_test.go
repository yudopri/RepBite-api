package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"gymrat/internal/model"
)

type fakeValidator struct {
	claims model.GoogleClaims
	err    error
}

func (v fakeValidator) Validate(context.Context, string) (model.GoogleClaims, error) {
	return v.claims, v.err
}

type fakeUserStore struct {
	userID      string
	session     model.UserSession
	createdSess model.NewSession
}

func (s *fakeUserStore) UpsertUser(context.Context, model.UserUpsert) (string, error) {
	return s.userID, nil
}

func (s *fakeUserStore) CreateSession(_ context.Context, in model.NewSession) (model.UserSession, error) {
	s.createdSess = in
	return s.session, nil
}

func TestAuthServiceLoginReturnsUserProfile(t *testing.T) {
	store := &fakeUserStore{
		userID: "user-uuid-1",
		session: model.UserSession{
			ExpiresAt: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC),
		},
	}
	svc := NewAuthService(
		fakeValidator{claims: model.GoogleClaims{
			Email:      "Owner@Example.com",
			Subject:    "google-sub-1",
			Name:       "Owner",
			PictureURL: "https://example.com/a.png",
		}},
		store,
		"owner@example.com",
		7*24*time.Hour,
	)

	resp, err := svc.Login(context.Background(), "id-token", "agent", "127.0.0.1")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if resp.SessionToken == "" {
		t.Fatal("expected non-empty session token")
	}
	want := model.GoogleLoginUser{
		ID:         "user-uuid-1",
		Email:      "owner@example.com",
		Name:       "Owner",
		PictureURL: "https://example.com/a.png",
	}
	if resp.User != want {
		t.Fatalf("User = %+v, want %+v", resp.User, want)
	}
}

func TestAuthServiceLoginRejectsNonWhitelistedEmail(t *testing.T) {
	svc := NewAuthService(
		fakeValidator{claims: model.GoogleClaims{Email: "other@example.com"}},
		&fakeUserStore{userID: "user-uuid-1"},
		"owner@example.com",
		time.Hour,
	)

	_, err := svc.Login(context.Background(), "id-token", "agent", "127.0.0.1")
	if !errors.Is(err, ErrEmailNotAllowed) {
		t.Fatalf("err = %v, want ErrEmailNotAllowed", err)
	}
}
