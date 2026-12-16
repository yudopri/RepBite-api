package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gymrat/internal/model"
)

// UpsertUser membuat user baru atau memperbarui klaim Google-nya, lalu
// mengembalikan id user (UUID lowercase yang digenerate server).
func (s *Store) UpsertUser(ctx context.Context, in model.UserUpsert) (string, error) {
	now := time.Now().UTC()
	id := model.NewUUID()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin upsert user: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const q = `
INSERT INTO users (id, email, google_sub, display_name, avatar_url, created_at, updated_at, last_login_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
    google_sub   = COALESCE(VALUES(google_sub), google_sub),
    display_name = COALESCE(VALUES(display_name), display_name),
    avatar_url   = COALESCE(VALUES(avatar_url), avatar_url),
    last_login_at = VALUES(last_login_at),
    updated_at   = VALUES(updated_at)`
	_, err = tx.ExecContext(ctx, q,
		id,
		in.Email,
		emptyToNilArg(in.GoogleSub),
		emptyToNilArg(in.DisplayName),
		emptyToNilArg(in.AvatarURL),
		now, now, now,
	)
	if err != nil {
		return "", fmt.Errorf("upsert user %s: %w", in.Email, err)
	}

	// INSERT ... ON DUPLICATE KEY tidak mengembalikan id yang sudah ada,
	// jadi id dibaca balik di dalam transaksi yang sama.
	var userID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE email = ?`, in.Email).Scan(&userID); err != nil {
		return "", fmt.Errorf("ambil id user %s: %w", in.Email, err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit upsert user: %w", err)
	}
	return userID, nil
}

// CreateSession menyimpan sesi baru. Yang disimpan hanyalah token_hash;
// token mentah tidak pernah diterima fungsi ini.
func (s *Store) CreateSession(ctx context.Context, in model.NewSession) (model.UserSession, error) {
	now := time.Now().UTC()
	id := model.NewUUID()

	const q = `
INSERT INTO user_sessions (id, user_id, email, token_hash, created_at, last_used_at, expires_at, user_agent, ip_address)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := s.db.ExecContext(ctx, q,
		id,
		model.NormalizeUUID(in.UserID),
		in.Email,
		in.TokenHash,
		now, now, in.ExpiresAt,
		emptyToNilArg(trimRunes(in.UserAgent, 512)),
		emptyToNilArg(trimRunes(in.IPAddress, 45)),
	)
	if err != nil {
		return model.UserSession{}, fmt.Errorf("insert user_session: %w", err)
	}
	return model.UserSession{
		ID:         id,
		UserID:     model.NormalizeUUID(in.UserID),
		Email:      in.Email,
		ExpiresAt:  in.ExpiresAt,
		CreatedAt:  now,
		LastUsedAt: now,
	}, nil
}

// FindActiveSessionByTokenHash mencari sesi berdasarkan hash token.
// "Active" berarti belum di-revoke; kedaluwarsa diperiksa middleware
// karena middleware juga yang memperpanjangnya.
func (s *Store) FindActiveSessionByTokenHash(ctx context.Context, tokenHash string) (model.UserSession, bool, error) {
	const q = `
SELECT id, user_id, email, expires_at, created_at, last_used_at
FROM user_sessions
WHERE token_hash = ? AND revoked_at IS NULL`
	var sess model.UserSession
	err := s.db.QueryRowContext(ctx, q, tokenHash).Scan(
		&sess.ID, &sess.UserID, &sess.Email, &sess.ExpiresAt, &sess.CreatedAt, &sess.LastUsedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.UserSession{}, false, nil
	}
	if err != nil {
		return model.UserSession{}, false, fmt.Errorf("query user_session: %w", err)
	}
	return sess, true, nil
}

// ExtendSession memperpanjang sesi (sliding expiration): expires_at dan
// last_used_at diperbarui hanya bila sesi masih berlaku saat perpanjangan
// dilakukan. Mengembalikan false bila baris tidak lagi bisa diperpanjang.
func (s *Store) ExtendSession(ctx context.Context, sessionID string, now, expiresAt time.Time) (bool, error) {
	const q = `
UPDATE user_sessions
SET expires_at = ?, last_used_at = ?
WHERE id = ? AND revoked_at IS NULL AND expires_at > ?`
	res, err := s.db.ExecContext(ctx, q, expiresAt, now, sessionID, now)
	if err != nil {
		return false, fmt.Errorf("extend user_session: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("rows affected extend session: %w", err)
	}
	return n == 1, nil
}
