package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"workgraph.local/platform/internal/access"
	captureapp "workgraph.local/platform/internal/capture/application"
	capture "workgraph.local/platform/internal/capture/domain"
	"workgraph.local/platform/internal/platform/postgres"
	retrievalapp "workgraph.local/platform/internal/retrieval/application"
	"workgraph.local/platform/internal/retrieval/domain"
)

func TestLexicalRankRemainsExactForDuplicateAndDistinctChunks(t *testing.T) {
	for _, repeat := range []bool{false, true} {
		t.Run(fmt.Sprintf("repeat=%t", repeat), func(t *testing.T) {
			pool := database(t)
			seed(t, pool)
			ctx := context.Background()
			captures := captureapp.NewService(postgres.NewCaptureStore(pool))
			store := postgres.NewRetrievalStore(pool)
			index := retrievalapp.NewIndexer(store)
			for i := 1; i <= 20; i++ {
				content := "needle archive "
				if !repeat {
					content += fmt.Sprintf("record%d ", i)
				}
				source := snapshot()
				source.SessionID = fmt.Sprintf("22222222-2222-4222-8222-%012d", i)
				source.Messages = []capture.Message{
					{Role: "user", Text: strings.Repeat(content, 120)},
					{Role: "assistant", Text: strings.Repeat(content, 120)},
				}
				if _, err := captures.Ingest(ctx, subject, source); err != nil {
					t.Fatal(err)
				}
				if worked, err := index.ReconcileOnce(ctx); err != nil || !worked {
					t.Fatal(worked, err)
				}
			}
			principal := access.Principal{UserID: reader, Scopes: []access.Permission{access.ReadCapture}}
			query := domain.Query{ProjectID: project, Text: "needle archive", Limit: 5}
			search := retrievalapp.NewService(store)
			seen := map[string]bool{}
			for range 2 {
				result, err := search.Search(ctx, principal, query)
				if err != nil || len(result.Items) != 5 || result.Next == nil {
					t.Fatal(result, err)
				}
				for _, item := range result.Items {
					if seen[item.ID] {
						t.Fatal("duplicate id across search pages", item.ID)
					}
					seen[item.ID] = true
					var expected float64
					err = pool.QueryRow(ctx, `SELECT ts_rank_cd(d.lexical,
 plainto_tsquery('simple',$2)||plainto_tsquery('english',$2),32)
 + CASE WHEN position(lower($2) IN lower(d.title_terms))>0 THEN 1.0 ELSE 0.0 END
 FROM retrieval_chunks d WHERE d.id=$1`, item.ID, query.Text).Scan(&expected)
					if err != nil || expected != item.Score {
						t.Fatalf("ranking changed: got %g, expected %g: %v", item.Score, expected, err)
					}
				}
				query.After = result.Next
			}
		})
	}
}
