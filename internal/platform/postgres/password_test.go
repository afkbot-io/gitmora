package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"workgraph.local/platform/internal/access"
	"workgraph.local/platform/internal/identity/application"
	"workgraph.local/platform/internal/identity/domain"
	"workgraph.local/platform/internal/platform/postgres"
)

func TestPasswordLoginKeepsLocalUserAndRevokesOnlyItsOwnSessions(t *testing.T) {
	pool := database(t)
	seed(t, pool)
	ctx := context.Background()
	store := postgres.NewIdentityStore(pool)
	cfg := oidcConfig()
	cfg.PasswordEnabled = true
	if err := store.ActivatePassword(ctx, cfg.PasswordFingerprint()); err != nil {
		t.Fatal(err)
	}
	svc := application.NewService(store, nil, cfg, time.Now)
	setPassword := func(password string) {
		t.Helper()
		digest, err := domain.NewPasswordDigest([]byte(password))
		if err != nil {
			t.Fatal(err)
		}
		if err = store.SetPassword(ctx, reader, "engineer", digest); err != nil {
			t.Fatal(err)
		}
	}
	setPassword("initial fixture passphrase")
	if _, err := svc.PasswordLogin(ctx, "invented-user", []byte("initial fixture passphrase"), ""); !errors.Is(err, domain.ErrLogin) {
		t.Fatal("unknown username:", err)
	}
	login, err := svc.PasswordLogin(ctx, "Engineer", []byte("initial fixture passphrase"), "")
	if err != nil || login.Session.Principal.UserID != reader || login.Session.BindingID != "" {
		t.Fatal("local login did not use existing account:", err)
	}
	if err = store.Activate(ctx, cfg.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	if err = store.Activate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Authenticate(ctx, login.Cookie); err != nil {
		t.Fatal("OIDC disable interrupted local session:", err)
	}
	for i := 0; i < 4; i++ {
		if _, err = svc.PasswordLogin(ctx, "engineer", []byte("wrong fixture passphrase"), login.Cookie); !errors.Is(err, domain.ErrLogin) {
			t.Fatal("wrong password:", err)
		}
	}
	if _, err = svc.PasswordLogin(ctx, "engineer", []byte("initial fixture passphrase"), login.Cookie); !errors.Is(err, domain.ErrPasswordRate) {
		t.Fatal("account attempt limit was bypassed:", err)
	}
	if _, err = svc.Authenticate(ctx, login.Cookie); err != nil {
		t.Fatal("failed login interrupted current session:", err)
	}
	setPassword("rotated fixture passphrase")
	if _, err = svc.Authenticate(ctx, login.Cookie); !errors.Is(err, access.ErrUnauthenticated) {
		t.Fatal("replaced password retained local session:", err)
	}
	updated, err := svc.PasswordLogin(ctx, "engineer", []byte("rotated fixture passphrase"), "")
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Logout(ctx, updated.Cookie); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Authenticate(ctx, updated.Cookie); !errors.Is(err, access.ErrUnauthenticated) {
		t.Fatal("logout retained local session:", err)
	}
	updated, err = svc.PasswordLogin(ctx, "engineer", []byte("rotated fixture passphrase"), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{"", cfg.PasswordFingerprint()} {
		if err = store.ActivatePassword(ctx, policy); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = svc.Authenticate(ctx, updated.Cookie); !errors.Is(err, access.ErrUnauthenticated) {
		t.Fatal("policy rollback revived old session:", err)
	}
}
