package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"workgraph.local/platform/internal/access"
	captureapp "workgraph.local/platform/internal/capture/application"
	capture "workgraph.local/platform/internal/capture/domain"
	"workgraph.local/platform/internal/platform/postgres"
	retrievalapp "workgraph.local/platform/internal/retrieval/application"
	retrieval "workgraph.local/platform/internal/retrieval/domain"
)

func TestCaptureRetentionErasesCompleteFamilyAndFencesReplay(t *testing.T) {
	pool := database(t)
	seed(t, pool)
	ctx := context.Background()
	store := postgres.NewCaptureStore(pool)
	service := captureapp.NewService(store)
	root := snapshot()
	original, err := service.Ingest(ctx, subject, root)
	if err != nil {
		t.Fatal(err)
	}
	follow := root
	follow.SessionID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	follow.Continuation = &capture.Continuation{RootSessionID: root.SessionID, PreviousSessionID: root.SessionID, PreviousRevision: 1, PreviousDigest: original.Digest, Segment: 2, Reason: "window"}
	if _, err = service.Ingest(ctx, subject, follow); err != nil {
		t.Fatal(err)
	}
	fresh := root
	fresh.SessionID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	fresh.Messages = []capture.Message{{Role: "assistant", Text: "Fresh capture stays searchable"}}
	if _, err = service.Ingest(ctx, subject, fresh); err != nil {
		t.Fatal(err)
	}
	index := postgres.NewRetrievalStore(pool)
	for range 3 {
		if ran, e := retrievalapp.NewIndexer(index).ReconcileOnce(ctx); e != nil || !ran {
			t.Fatal(ran, e)
		}
	}
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	if _, err = pool.Exec(ctx, `UPDATE capture_revisions SET created_at=$1 WHERE session_id<>$2`, cutoff.Add(-time.Hour), fresh.SessionID); err != nil {
		t.Fatal(err)
	}
	partial, err := store.CaptureRetention(ctx, repository, cutoff, 1, "")
	if err != nil || len(partial.Families) != 0 {
		t.Fatal("family was split", partial, err)
	}
	plan, err := store.CaptureRetention(ctx, repository, cutoff, 50, "")
	if err != nil || plan.Applied || len(plan.Families) != 1 || len(plan.Families[0].SessionIDs) != 2 || plan.Families[0].RevisionCount != 2 {
		t.Fatal(plan, err)
	}
	if count(t, pool, "capture_revisions") != 3 {
		t.Fatal("preview mutated data")
	}
	if _, err = store.CaptureRetention(ctx, repository, cutoff, 50, strings.Repeat("0", 64)); !errors.Is(err, postgres.ErrCaptureRetentionChanged) {
		t.Fatal("mismatched plan was applied", err)
	}
	applied, err := store.CaptureRetention(ctx, repository, cutoff, 50, plan.Fingerprint)
	if err != nil || !applied.Applied || applied.Fingerprint != plan.Fingerprint {
		t.Fatal(applied, err)
	}
	for _, table := range []string{"capture_sessions", "capture_revisions", "retrieval_jobs", "outbox_events"} {
		if count(t, pool, table) != 1 {
			t.Fatal("retained or missing records", table)
		}
	}
	if _, err = service.Get(ctx, reader, repository, root.SessionID, 0); !errors.Is(err, captureapp.ErrNotFound) {
		t.Fatal("retired source still readable", err)
	}
	if _, err = service.Ingest(ctx, subject, root); !errors.Is(err, captureapp.ErrRetired) {
		t.Fatal("retired retry passed", err)
	}
	follow.SessionID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	if _, err = service.Ingest(ctx, subject, follow); !errors.Is(err, captureapp.ErrRetired) {
		t.Fatal("retired parent could be extended", err)
	}
	result, err := retrievalapp.NewService(index).Search(ctx, access.Principal{UserID: reader, Scopes: []access.Permission{access.ReadCapture}}, retrieval.Query{ProjectID: project, Text: "searchable"})
	if err != nil || len(result.Items) != 1 || result.Items[0].Source.SessionID != fresh.SessionID {
		t.Fatal(result, err)
	}
	if _, err = store.CaptureRetention(ctx, repository, cutoff, 50, plan.Fingerprint); !errors.Is(err, postgres.ErrCaptureRetentionChanged) {
		t.Fatal("old plan was reused", err)
	}
}

func TestCaptureRetentionKeepsRecentAndUnverifiedFamilies(t *testing.T) {
	pool := database(t)
	seed(t, pool)
	ctx := context.Background()
	store := postgres.NewCaptureStore(pool)
	service := captureapp.NewService(store)
	root := snapshot()
	original, err := service.Ingest(ctx, subject, root)
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Hour)
	if _, err = pool.Exec(ctx, `UPDATE capture_revisions SET created_at=$1`, before.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	old, err := store.CaptureRetention(ctx, repository, before, 10, "")
	if err != nil || len(old.Families) != 1 {
		t.Fatal(old, err)
	}
	child := root
	child.SessionID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	child.Continuation = &capture.Continuation{RootSessionID: root.SessionID, PreviousSessionID: root.SessionID, PreviousRevision: 1, PreviousDigest: original.Digest, Segment: 2, Reason: "window"}
	if _, err = service.Ingest(ctx, subject, child); err != nil {
		t.Fatal(err)
	}
	if _, err = store.CaptureRetention(ctx, repository, before, 10, old.Fingerprint); !errors.Is(err, postgres.ErrCaptureRetentionChanged) {
		t.Fatal("stale plan was applied after a new capture", err)
	}
	broken := root
	broken.SessionID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	broken.Continuation = &capture.Continuation{RootSessionID: root.SessionID, PreviousSessionID: child.SessionID, PreviousRevision: 1, PreviousDigest: strings.Repeat("f", 64), Segment: 3, Reason: "window"}
	if _, err = service.Ingest(ctx, subject, broken); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE capture_revisions SET created_at=$1`, before.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	plan, err := store.CaptureRetention(ctx, repository, before, 10, "")
	if err != nil || len(plan.Families) != 0 || count(t, pool, "capture_revisions") != 3 {
		t.Fatal("unverified chain entered retention plan", plan, err)
	}
}
