package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	directory "workgraph.local/platform/internal/directory/domain"
	"workgraph.local/platform/internal/identifier"
	"workgraph.local/platform/internal/identity/domain"
)

func (s *IdentityStore) ActivatePassword(ctx context.Context, configuration string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = directoryLock(ctx, tx); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE identity_runtime SET password_configuration=$1 WHERE id=1 AND password_configuration<>$1`, configuration)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		if err = closePasswordSessions(ctx, tx, ""); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *IdentityStore) SetPassword(ctx context.Context, userID, username string, digest []byte) error {
	name, err := directory.Username(username)
	if err != nil || !identifier.Valid(userID) || !domain.ValidPasswordDigest(digest) {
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
	tag, err := tx.Exec(ctx, `INSERT INTO identity_passwords(user_id,username,digest)
 SELECT id,$2,$3 FROM users WHERE id=$1 AND enabled AND deleted_at IS NULL
 ON CONFLICT(user_id) DO UPDATE SET username=EXCLUDED.username,digest=EXCLUDED.digest,version=nextval('directory_revision')`, userID, name, digest)
	if err != nil {
		return identityWriteError(err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrConflict
	}
	if err = closePasswordSessions(ctx, tx, userID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM identity_password_attempts WHERE bucket=$1`, "user:"+name); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func closePasswordSessions(ctx context.Context, tx pgx.Tx, userID string) error {
	const selector = `password_version IS NOT NULL AND ($1='' OR user_id=NULLIF($1,'')::uuid) AND revoked_at IS NULL`
	_, err := tx.Exec(ctx, `WITH RECURSIVE roots(id) AS (
 SELECT token_id FROM identity_sessions WHERE `+selector+`
 UNION SELECT t.id FROM api_tokens t JOIN roots r ON t.parent_id=r.id
 ) UPDATE api_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE id IN (SELECT id FROM roots)`, userID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE identity_sessions SET revoked_at=now() WHERE `+selector, userID)
	return err
}

// PasswordCandidate reserves an attempt before the caller derives the hash. The shared budget bounds
// the number of short-lived per-login rows and applies across API processes behind any proxy.
func (s *IdentityStore) PasswordCandidate(ctx context.Context, username string) (domain.PasswordCredential, error) {
	var candidate domain.PasswordCredential
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return candidate, err
	}
	defer tx.Rollback(ctx)
	if err = countPasswordAttempt(ctx, tx, "global", 120); err != nil {
		return candidate, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM identity_password_attempts WHERE expires_at<=now()`); err != nil {
		return candidate, err
	}
	err = countPasswordAttempt(ctx, tx, "user:"+username, 5)
	if errors.Is(err, domain.ErrPasswordRate) {
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return candidate, commitErr
		}
	}
	if err != nil {
		return candidate, err
	}
	err = tx.QueryRow(ctx, `SELECT p.user_id::text,p.version,p.digest FROM identity_passwords p
 JOIN users u ON u.id=p.user_id AND u.enabled AND u.deleted_at IS NULL WHERE p.username=$1`, username).
		Scan(&candidate.UserID, &candidate.Version, &candidate.Digest)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return candidate, err
	}
	return candidate, tx.Commit(ctx)
}

func countPasswordAttempt(ctx context.Context, tx pgx.Tx, key string, limit int) error {
	tag, err := tx.Exec(ctx, `INSERT INTO identity_password_attempts AS a(bucket,attempts,expires_at)
 VALUES($1,1,now()+interval '60 seconds') ON CONFLICT(bucket) DO UPDATE SET
 attempts=CASE WHEN a.expires_at<=now() THEN 1 ELSE a.attempts+1 END,
 expires_at=CASE WHEN a.expires_at<=now() THEN EXCLUDED.expires_at ELSE a.expires_at END
 WHERE a.expires_at<=now() OR a.attempts<$2`, key, limit)
	if err == nil && tag.RowsAffected() == 0 {
		return domain.ErrPasswordRate
	}
	return err
}
