// Package service berisi logika bisnis: verifikasi Google ID token +
// email whitelist + pembuatan sliding session, dan komunikasi ke Gemini.
package service

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"gymrat/internal/model"

	"google.golang.org/api/idtoken"
)

// Error sentinel. Handler memetakan keduanya ke status HTTP:
// ErrInvalidIDToken -> 401, ErrEmailNotAllowed -> 403.
var (
	ErrInvalidIDToken  = errors.New("google id token tidak valid")
	ErrEmailNotAllowed = errors.New("email tidak ada di whitelist (ALLOWED_EMAIL)")
)

// GoogleValidator memverifikasi ID token dan mengembalikan klaimnya.
// Diimplementasikan oleh GoogleIDTokenValidator di bawah.
type GoogleValidator interface {
	Validate(ctx context.Context, idToken string) (model.GoogleClaims, error)
}

// UserStore adalah kebutuhan persistensi auth service dari repository.
type UserStore interface {
	UpsertUser(ctx context.Context, in model.UserUpsert) (string, error)
	CreateSession(ctx context.Context, in model.NewSession) (model.UserSession, error)
}

// AuthService menegakkan whitelist email dan menerbitkan sliding session.
type AuthService struct {
	validator    GoogleValidator
	store        UserStore
	allowedEmail string // lowercase
	ttl          time.Duration
}

func NewAuthService(validator GoogleValidator, store UserStore, allowedEmail string, ttl time.Duration) *AuthService {
	return &AuthService{
		validator:    validator,
		store:        store,
		allowedEmail: strings.ToLower(strings.TrimSpace(allowedEmail)),
		ttl:          ttl,
	}
}

// Login memverifikasi token, mengecek whitelist secara persis, meng-UPSERT
// user, lalu membuat sesi baru seumur TTL (7 hari). Token mentah hasil
// generate hanya dikembalikan ke caller; yang disimpan DB adalah hash-nya.
func (s *AuthService) Login(ctx context.Context, idToken, userAgent, ipAddress string) (model.GoogleLoginResponse, error) {
	claims, err := s.validator.Validate(ctx, idToken)
	if err != nil {
		return model.GoogleLoginResponse{}, fmt.Errorf("%w: %w", ErrInvalidIDToken, err)
	}
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if email != s.allowedEmail {
		return model.GoogleLoginResponse{}, ErrEmailNotAllowed
	}

	userID, err := s.store.UpsertUser(ctx, model.UserUpsert{
		Email:       email,
		GoogleSub:   claims.Subject,
		DisplayName: claims.Name,
		AvatarURL:   claims.PictureURL,
	})
	if err != nil {
		return model.GoogleLoginResponse{}, fmt.Errorf("upsert user: %w", err)
	}

	token, err := randomSessionToken()
	if err != nil {
		return model.GoogleLoginResponse{}, err
	}
	expiresAt := time.Now().UTC().Add(s.ttl)
	sess, err := s.store.CreateSession(ctx, model.NewSession{
		UserID:    userID,
		Email:     email,
		TokenHash: model.HashSessionToken(token),
		ExpiresAt: expiresAt,
		UserAgent: userAgent,
		IPAddress: ipAddress,
	})
	if err != nil {
		return model.GoogleLoginResponse{}, fmt.Errorf("create session: %w", err)
	}
	return model.GoogleLoginResponse{
		SessionToken: token,
		ExpiresAt:    sess.ExpiresAt,
		User: model.GoogleLoginUser{
			ID:         userID,
			Email:      email,
			Name:       claims.Name,
			PictureURL: claims.PictureURL,
		},
	}, nil
}

// randomSessionToken membuat token sesi 32-byte acak (64 karakter hex).
func randomSessionToken() (string, error) {
	b := make([]byte, 32)
	if _, err := crand.Read(b); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// --- Validator Google ID token ---------------------------------------------

// GoogleIDTokenValidator memverifikasi token memakai
// google.golang.org/api/idtoken.Validate terhadap GOOGLE_CLIENT_ID,
// persis seperti alur resmi Google Sign-In.
type GoogleIDTokenValidator struct {
	clientID string
}

func NewGoogleIDTokenValidator(clientID string) *GoogleIDTokenValidator {
	return &GoogleIDTokenValidator{clientID: clientID}
}

func (v *GoogleIDTokenValidator) Validate(ctx context.Context, idToken string) (model.GoogleClaims, error) {
	payload, err := idtoken.Validate(ctx, idToken, v.clientID)
	if err != nil {
		return model.GoogleClaims{}, err
	}
	emailRaw, ok := payload.Claims["email"].(string)
	if !ok || strings.TrimSpace(emailRaw) == "" {
		return model.GoogleClaims{}, fmt.Errorf("id token tidak memiliki claim email")
	}
	// Bila Google mengirim email_verified dan nilainya false, tolak walau
	// alamatnya sama dengan whitelist.
	if verified, ok := payload.Claims["email_verified"].(bool); ok && !verified {
		return model.GoogleClaims{}, fmt.Errorf("email di id token belum terverifikasi Google")
	}
	return model.GoogleClaims{
		Email:      strings.ToLower(strings.TrimSpace(emailRaw)),
		Subject:    payload.Subject,
		Name:       claimString(payload.Claims, "name"),
		PictureURL: claimString(payload.Claims, "picture"),
	}, nil
}

func claimString(claims map[string]any, key string) string {
	if s, ok := claims[key].(string); ok {
		return s
	}
	return ""
}
