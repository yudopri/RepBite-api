package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"gymrat/internal/model"
	"gymrat/internal/service"
)

// AuthService adalah kebutuhan handler dari service layer.
type AuthService interface {
	Login(ctx context.Context, idToken, userAgent, ipAddress string) (model.GoogleLoginResponse, error)
}

type AuthHandler struct {
	auth   AuthService
	logger *slog.Logger
}

func NewAuthHandler(auth AuthService, logger *slog.Logger) *AuthHandler {
	return &AuthHandler{auth: auth, logger: logger}
}

// Login menangani POST /api/auth/google.
//
// Body:   {"id_token":"..."}
// Sukses: 200 {"session_token":"...","expires_at":"..."}
// Token Google tidak valid -> 401. Email di luar ALLOWED_EMAIL -> 403.
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)

	var req model.GoogleLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Body JSON tidak valid; field id_token wajib diisi.")
		return
	}
	idToken := strings.TrimSpace(req.IDToken)
	if idToken == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Field id_token wajib diisi.")
		return
	}

	resp, err := h.auth.Login(r.Context(), idToken, r.UserAgent(), clientIP(r))
	switch {
	case errors.Is(err, service.ErrEmailNotAllowed):
		writeError(w, http.StatusForbidden, "email_not_allowed", "Email Google ini tidak diizinkan masuk.")
		return
	case errors.Is(err, service.ErrInvalidIDToken):
		writeError(w, http.StatusUnauthorized, "invalid_token", "Google ID token tidak valid atau sudah kedaluwarsa.")
		return
	case err != nil:
		h.logger.Error("google login failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Login gagal di server. Coba lagi nanti.")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
