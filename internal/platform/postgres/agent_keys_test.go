package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"workgraph.local/platform/internal/access"
	directoryapp "workgraph.local/platform/internal/directory/application"
	directory "workgraph.local/platform/internal/directory/domain"
	identityapp "workgraph.local/platform/internal/identity/application"
	identity "workgraph.local/platform/internal/identity/domain"
	"workgraph.local/platform/internal/platform/postgres"
	retrieval "workgraph.local/platform/internal/retrieval/domain"
)

func TestLocalPasswordSessionIssuesProjectScopedMCPKey(t *testing.T) {
	pool := database(t)
	seed(t, pool)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "INSERT INTO user_handles(user_id,username) VALUES($1,'team-agent')", subject); err != nil {
		t.Fatal(err)
	}
	cfg, err := identity.NormalizeConfig(identity.Config{
		LocalPasswordEnabled: true, PublicURL: "http://127.0.0.1:8080",
		AuthStyle: "basic", Policy: identity.Policy, SessionSeconds: 900,
	})
	if err != nil {
		t.Fatal(err)
	}
	store := postgres.NewIdentityStore(pool)
	if err = store.Activate(ctx, cfg.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	pass := []byte("synthetic-local-password")
	if err = store.SetLocalPassword(ctx, subject, pass); err != nil {
		t.Fatal(err)
	}
	if err = store.SetLoginEmail(ctx, subject, "Agent@Example.test"); err != nil {
		t.Fatal(err)
	}
	if err = store.SetLoginEmail(ctx, reader, "agent@example.test"); !errors.Is(err, identity.ErrConflict) {
		t.Fatal("login email was assigned to a second account", err)
	}
	service := identityapp.NewService(store, nil, cfg, time.Now)
	if _, _, err = service.Start(ctx); !errors.Is(err, identity.ErrProvider) {
		t.Fatal("external login unexpectedly started", err)
	}
	if _, err = service.FinishPassword(ctx, "team-agent", "incorrect-password", ""); !errors.Is(err, identity.ErrLogin) {
		t.Fatal("invalid password accepted", err)
	}
	legacyLogin, err := service.FinishPassword(ctx, "team-agent", string(pass), "")
	if err != nil || legacyLogin.Session.Principal.UserID != subject {
		t.Fatal("existing username login was lost", err)
	}
	if _, err = service.FinishPassword(ctx, "agent@example.test", "incorrect-password", ""); !errors.Is(err, identity.ErrLogin) {
		t.Fatal("invalid password for an email accepted", err)
	}
	login, err := service.FinishPassword(ctx, " AGENT@EXAMPLE.TEST ", string(pass), "")
	if err != nil {
		t.Fatal(err)
	}
	if login.Session.Principal.UserID != subject {
		t.Fatal("login selected a different account")
	}
	directoryService := directoryapp.NewService(postgres.NewDirectoryStore(pool), time.Now)
	input := directory.TokenInput{
		RequestID: requestID(t), Label: "Selected MCP", Scopes: []access.Permission{access.ReadCapture},
		TTLSeconds: 365 * 86400, ProjectAccess: "selected", ProjectIDs: []string{project},
	}
	token, err := directoryService.IssueToken(ctx, login.Session.Principal, input)
	if err != nil {
		t.Fatal(err)
	}
	if token.Token.ParentID != "" || token.Token.ExpiresAt.Sub(token.Token.CreatedAt) != 365*24*time.Hour {
		t.Fatal("key is not an independent one-year MCP grant")
	}
	cs := postgres.NewCredentialStore(pool)
	if _, err = cs.Authenticate(ctx, token.Secret); !errors.Is(err, access.ErrUnauthenticated) {
		t.Fatal("MCP key accepted for REST", err)
	}
	p, err := cs.AuthenticateMCP(ctx, token.Secret)
	if err != nil || !slices.Equal(p.AgentProjectIDs, []string{project}) {
		t.Fatal("MCP key lost project scope", err)
	}
	future := requestID(t)
	if _, err = pool.Exec(ctx, "INSERT INTO projects(id,name) VALUES($1,'Future')", future); err != nil {
		t.Fatal(err)
	}
	input.RequestID = requestID(t)
	input.ProjectIDs = []string{project, future}
	if _, err = directoryService.IssueToken(ctx, login.Session.Principal, input); !errors.Is(err, access.ErrDenied) {
		t.Fatal("issued a key for a project outside membership", err)
	}
	input.RequestID = requestID(t)
	input.ProjectAccess, input.ProjectIDs = "all", nil
	all, err := directoryService.IssueToken(ctx, login.Session.Principal, input)
	if err != nil {
		t.Fatal(err)
	}
	allProjects, err := cs.AuthenticateMCP(ctx, all.Secret)
	if err != nil {
		t.Fatal(err)
	}
	retrievalStore := postgres.NewRetrievalStore(pool)
	if err = retrievalStore.Authorize(ctx, allProjects, retrieval.Query{ProjectID: future}); !errors.Is(err, access.ErrDenied) {
		t.Fatal("all projects key bypassed membership", err)
	}
	if _, err = pool.Exec(ctx, "INSERT INTO memberships(project_id,user_id,role) VALUES($1,$2,'reader')", future, subject); err != nil {
		t.Fatal(err)
	}
	if err = retrievalStore.Authorize(ctx, allProjects, retrieval.Query{ProjectID: future}); err != nil {
		t.Fatal("all projects key did not follow new membership", err)
	}
	if err = retrievalStore.Authorize(ctx, p, retrieval.Query{ProjectID: future}); !errors.Is(err, access.ErrDenied) {
		t.Fatal("selected key crossed project boundary", err)
	}
	if err = store.SetLocalPassword(ctx, subject, []byte("new-synthetic-local-password")); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Authenticate(ctx, login.Cookie); !errors.Is(err, access.ErrUnauthenticated) {
		t.Fatal("password reset did not close the old browser session", err)
	}
	if _, err = cs.AuthenticateMCP(ctx, token.Secret); err != nil {
		t.Fatal("browser session change revoked an independent agent key", err)
	}
}
