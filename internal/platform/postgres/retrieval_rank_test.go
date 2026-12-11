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
	for _, shape := range []string{"same_text", "same_positions", "different_positions"} {
		t.Run(shape, func(t *testing.T) {
			pool := database(t)
			seed(t, pool)
			ctx := context.Background()
			captures := captureapp.NewService(postgres.NewCaptureStore(pool))
			store := postgres.NewRetrievalStore(pool)
			index := retrievalapp.NewIndexer(store)
			for i := 1; i <= 24; i++ {
				content := "needle record archive "
				switch shape {
				case "same_positions":
					content = fmt.Sprintf("needle record%d archive ", i)
					if i%8 == 0 {
						content = fmt.Sprintf("needle archive record%d ", i)
					}
				case "different_positions":
					content = fmt.Sprintf("needle record%d %sarchive ", i, strings.Repeat("gap ", i))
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
			rows, err := pool.Query(ctx, `WITH terms AS (
 SELECT plainto_tsquery('simple',$1)||plainto_tsquery('english',$1) AS query
 ), ranked AS (
 SELECT DISTINCT ON (d.job_id,d.part) d.id,j.source_observed_at,
 ts_rank_cd(d.lexical,terms.query,32)
 + CASE WHEN position(lower($1) IN lower(d.title_terms))>0 THEN 1.0 ELSE 0.0 END AS score
 FROM retrieval_chunks d JOIN retrieval_jobs j ON j.id=d.job_id CROSS JOIN terms
 WHERE d.lexical@@terms.query OR d.part_lexical@@terms.query
 ORDER BY d.job_id,d.part,score DESC,d.id
 ) SELECT id,score FROM ranked ORDER BY score DESC,source_observed_at DESC,id LIMIT 10`, query.Text)
			if err != nil {
				t.Fatal(err)
			}
			type rankedHit struct {
				id    string
				score float64
			}
			var expected []rankedHit
			for rows.Next() {
				var item rankedHit
				if err = rows.Scan(&item.id, &item.score); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				expected = append(expected, item)
			}
			if rows.Err() != nil || len(expected) != 10 {
				t.Fatal("baseline ranking:", len(expected), rows.Err())
			}
			var position int
			for range 2 {
				result, err := search.Search(ctx, principal, query)
				if err != nil || len(result.Items) != 5 || result.Next == nil {
					t.Fatal(result, err)
				}
				for _, item := range result.Items {
					want := expected[position]
					if want.id != item.ID || want.score != item.Score {
						t.Fatalf("position %d: got (%s, %g), expected (%s, %g)", position, item.ID, item.Score, want.id, want.score)
					}
					position++
				}
				query.After = result.Next
			}
		})
	}
}
