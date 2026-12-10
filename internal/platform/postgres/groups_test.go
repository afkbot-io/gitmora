package postgres_test

import (
	"context"
	"errors"
	"testing"

	"workgraph.local/platform/internal/access"
	captureapp "workgraph.local/platform/internal/capture/application"
	"workgraph.local/platform/internal/directory/domain"
	"workgraph.local/platform/internal/platform/postgres"
)

func TestGroupGrantFencesCaptureAndDirectory(t *testing.T) {
	pool := database(t)
	seed(t, pool)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "UPDATE memberships SET role='admin' WHERE user_id=$1", subject); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM memberships WHERE user_id=$1", reader); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO user_handles(user_id,username) VALUES($1,'teammate')", reader); err != nil {
		t.Fatal(err)
	}
	store := postgres.NewDirectoryStore(pool)
	admin := directoryPrincipal(t, pool, subject, access.ReadDirectory, access.ManageDirectory)
	if _, err := pool.Exec(ctx, "UPDATE api_tokens SET auth_kind='browser' WHERE id=$1", admin.TokenID); err != nil {
		t.Fatal(err)
	}
	peer := directoryPrincipal(t, pool, reader, access.ReadDirectory, access.ReadCapture, access.WriteCapture)
	group, err := store.ChangeGroup(ctx, admin, project, domain.GroupChange{Action: "create", Name: "Разработка"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ChangeGroup(ctx, admin, project, domain.GroupChange{Action: "set_member", GroupID: group, Role: "writer", Account: "teammate"}); err != nil {
		t.Fatal(err)
	}
	captures := captureapp.NewService(postgres.NewCaptureStore(pool))
	if _, err = captures.Ingest(ctx, peer.UserID, snapshot()); !errors.Is(err, access.ErrDenied) {
		t.Fatal(err)
	}
	if _, err = store.ChangeGroup(ctx, admin, project, domain.GroupChange{Action: "attach", GroupID: group, Role: "reader"}); err != nil {
		t.Fatal(err)
	}
	page, err := store.Projects(ctx, peer, domain.Cursor{})
	if err != nil || len(page.Items) != 1 || page.Items[0].Role != "reader" {
		t.Fatal(page, err)
	}
	groups, err := store.Groups(ctx, admin, project)
	if err != nil || len(groups) != 1 || groups[0].MemberCount != 1 || groups[0].ProjectCount != 1 {
		t.Fatal(groups, err)
	}
	roster, err := store.GroupMembers(ctx, admin, project, group)
	if err != nil || len(roster) != 1 || roster[0].ID != reader || roster[0].Role != "writer" {
		t.Fatal(roster, err)
	}
	members, err := store.Members(ctx, peer, project, domain.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, member := range members.Items {
		if member.UserID == reader {
			found = member.Inherited && member.EffectiveRole == "reader" && member.Version == 0
		}
	}
	if !found {
		t.Fatalf("group-only member missing from project: %+v", members.Items)
	}
	if _, err = captures.Ingest(ctx, peer.UserID, snapshot()); !errors.Is(err, access.ErrDenied) {
		t.Fatal(err)
	}
	if _, err = store.ChangeGroup(ctx, admin, project, domain.GroupChange{Action: "attach", GroupID: group, Role: "writer"}); err != nil {
		t.Fatal(err)
	}
	if _, err = captures.Ingest(ctx, peer.UserID, snapshot()); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ChangeGroup(ctx, peer, project, domain.GroupChange{Action: "delete", GroupID: group}); !errors.Is(err, access.ErrDenied) {
		t.Fatal(err)
	}
	if _, err = store.ChangeGroup(ctx, admin, project, domain.GroupChange{Action: "remove_member", GroupID: group, UserID: reader}); err != nil {
		t.Fatal(err)
	}
	if _, err = captures.Get(ctx, peer.UserID, repository, snapshot().SessionID, 0); !errors.Is(err, access.ErrDenied) {
		t.Fatal(err)
	}
}
