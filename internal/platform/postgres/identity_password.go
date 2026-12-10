package postgres

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	directory "workgraph.local/platform/internal/directory/domain"
	"workgraph.local/platform/internal/identifier"
	"workgraph.local/platform/internal/identity/domain"
)

var dummyLocalPasswordHash, _ = bcrypt.GenerateFromPassword([]byte("gitmora-local-invalid-user"), bcrypt.DefaultCost)

// VerifyLocalPassword проверяет email или прежний логин и пароль локальной учётной записи.
func (s *IdentityStore) VerifyLocalPassword(ctx context.Context, login, password string) (domain.Binding, error) {
	name, err := directory.Username(login)
	if strings.Contains(strings.TrimPrefix(strings.TrimSpace(login), "@"), "@") {
		name, err = domain.LoginEmail(login)
	}
	if err != nil || len(password) < 1 || len(password) > 72 {
		return domain.Binding{}, domain.ErrLogin
	}
	if err = s.countLocalAttempt(ctx, domain.Hash([]byte(name))); err != nil {
		return domain.Binding{}, err
	}
	// Адреса и прежние логины не пересекаются. Оба поиска используют уникальные индексы.
	const loginUser = `(SELECT user_id FROM identity_login_emails WHERE email=$1 UNION ALL SELECT user_id FROM user_handles WHERE username=$1)`
	var hashed string
	err = s.pool.QueryRow(ctx, "SELECT p.password_hash FROM identity_local_passwords p JOIN users u ON u.id=p.user_id AND u.enabled AND u.deleted_at IS NULL WHERE p.user_id="+loginUser, name).Scan(&hashed)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.Binding{}, err
	}
	candidate := []byte(hashed)
	if hashed == "" {
		candidate = dummyLocalPasswordHash
	}
	if bcrypt.CompareHashAndPassword(candidate, []byte(password)) != nil || hashed == "" {
		return domain.Binding{}, domain.ErrLogin
	}
	binding, err := scanIdentityBinding(s.pool.QueryRow(ctx,
		"SELECT "+identityBindingColumns+" FROM identity_bindings b JOIN users u ON u.id=b.user_id AND u.enabled AND u.deleted_at IS NULL JOIN identity_local_passwords p ON p.user_id=u.id WHERE p.user_id="+loginUser+" AND b.issuer=$2 AND b.subject=u.id::text AND b.enabled AND p.password_hash=$3",
		name, domain.LocalPasswordIssuer, hashed))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Binding{}, domain.ErrLogin
	}
	return binding, err
}

func (s *IdentityStore) countLocalAttempt(ctx context.Context, key string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "DELETE FROM identity_local_attempts WHERE window_at < now() - interval '10 minutes'"); err != nil {
		return err
	}
	const query = "INSERT INTO identity_local_attempts(key,window_at,attempts) VALUES($1,now(),1) ON CONFLICT(key) DO UPDATE SET attempts=LEAST(identity_local_attempts.attempts+1, 100000) RETURNING attempts"
	var total, attempts int
	if err = tx.QueryRow(ctx, query, "*").Scan(&total); err != nil {
		return err
	}
	if total <= 200 {
		if err = tx.QueryRow(ctx, query, key).Scan(&attempts); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if total > 200 || attempts > 15 {
		return domain.ErrCapacity
	}
	return nil
}

// SetLoginEmail назначает адрес существующему пользователю без смены пароля, прав или привязок.
func (s *IdentityStore) SetLoginEmail(ctx context.Context, user, rawEmail string) error {
	email, err := domain.LoginEmail(rawEmail)
	if err != nil || !identifier.Valid(user) {
		return domain.ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = directoryLock(ctx, tx); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO identity_login_emails(user_id,email)
		SELECT id,$2 FROM users WHERE id=$1 AND enabled AND deleted_at IS NULL
		ON CONFLICT(user_id) DO UPDATE SET email=EXCLUDED.email`, user, email)
	if err != nil {
		return identityWriteError(err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrLogin
	}
	return tx.Commit(ctx)
}

// SetLocalPassword назначает пароль существующему пользователю с email или прежним логином.
func (s *IdentityStore) SetLocalPassword(ctx context.Context, user string, password []byte) error {
	if !identifier.Valid(user) || len(password) < 12 || len(password) > 72 {
		return domain.ErrInvalid
	}
	hash, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	id, err := identifier.New()
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = directoryLock(ctx, tx); err != nil {
		return err
	}
	var found bool
	err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users u WHERE u.id=$1 AND u.enabled AND u.deleted_at IS NULL AND (EXISTS(SELECT 1 FROM user_handles h WHERE h.user_id=u.id) OR EXISTS(SELECT 1 FROM identity_login_emails e WHERE e.user_id=u.id)))", user).Scan(&found)
	if err != nil {
		return err
	}
	if !found {
		return domain.ErrLogin
	}
	if err = tx.QueryRow(ctx, "INSERT INTO identity_bindings(id,user_id,issuer,subject) VALUES($1,$2,$3,$4) ON CONFLICT(issuer,subject) DO UPDATE SET enabled=TRUE,version=nextval('directory_revision') WHERE identity_bindings.user_id=EXCLUDED.user_id RETURNING id::text",
		id, user, domain.LocalPasswordIssuer, user).Scan(&id); err != nil {
		return err
	}
	if err = closeIdentityBinding(ctx, tx, id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO identity_local_passwords(user_id,password_hash) VALUES($1,$2) ON CONFLICT(user_id) DO UPDATE SET password_hash=EXCLUDED.password_hash", user, string(hash)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
