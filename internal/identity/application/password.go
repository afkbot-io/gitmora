package application

import (
	"context"
	"time"

	directory "workgraph.local/platform/internal/directory/domain"
	"workgraph.local/platform/internal/identity/domain"
)

func (s *Service) PasswordLogin(ctx context.Context, username string, password []byte, oldCookie string) (domain.Login, error) {
	if !s.config.PasswordEnabled {
		return domain.Login{}, domain.ErrProvider
	}
	name, err := directory.Username(username)
	if err != nil || len(password) == 0 || len(password) > domain.MaxPasswordBytes {
		return domain.Login{}, domain.ErrLogin
	}
	select {
	case s.passwordChecks <- struct{}{}:
		defer func() { <-s.passwordChecks }()
	default:
		return domain.Login{}, domain.ErrPasswordRate
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	candidate, err := s.store.PasswordCandidate(ctx, name)
	if err != nil {
		return domain.Login{}, err
	}
	if !domain.VerifyPassword(password, candidate.Digest) || candidate.UserID == "" {
		return domain.Login{}, domain.ErrLogin
	}
	return s.openSession(ctx, candidate.UserID, oldCookie, domain.PasswordSession, domain.SessionSeed{
		Configuration:   s.config.PasswordFingerprint(),
		PasswordVersion: candidate.Version,
	})
}
