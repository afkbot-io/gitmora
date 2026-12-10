package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"workgraph.local/platform/internal/identifier"
)

var (
	ErrCaptureRetentionInvalid = errors.New("invalid capture retention parameters")
	ErrCaptureRetentionChanged = errors.New("capture retention plan changed; preview again")
)

// CaptureRetentionPlan содержит только метаданные семейства, без текста или секретов.
type CaptureRetentionPlan struct {
	RepositoryID string                 `json:"repository_id"`
	Before       time.Time              `json:"before"`
	Limit        int                    `json:"limit"`
	Families     []CaptureRetentionItem `json:"families"`
	Fingerprint  string                 `json:"fingerprint,omitempty"`
	Applied      bool                   `json:"applied"`
}

type CaptureRetentionItem struct {
	RootSessionID string    `json:"root_session_id"`
	SessionIDs    []string  `json:"session_ids"`
	LastReceived  time.Time `json:"last_received"`
	RevisionCount int64     `json:"revision_count"`
}

// Группировка сохраняет всё семейство при свежем окне, промежутке в цепочке,
// смене владельца либо несовпадающей предыдущей ревизии.
const captureRetentionCandidates = `
WITH windows AS MATERIALIZED (
 SELECT s.session_id, s.originator_id, COALESCE(c.root_session_id,s.session_id) AS root_id,
        c.previous_session_id, c.previous_revision, c.previous_digest, COALESCE(c.segment,1) AS segment,
        x.started_at_text,x.agent_name,x.country_id,x.task_id,history.latest,history.total,
        CASE WHEN imported.canonical IS NOT NULL THEN convert_from(imported.canonical,'UTF8')::jsonb->'origin' END AS origin
 FROM capture_sessions s
 LEFT JOIN capture_context_scopes x USING(repository_id,session_id)
 LEFT JOIN capture_continuations c USING(repository_id,session_id)
 LEFT JOIN capture_revisions imported ON (imported.repository_id,imported.session_id,imported.revision)=(s.repository_id,s.session_id,s.latest_revision)
    AND x.agent_name IN ('entire-import','git-ai-import')
 CROSS JOIN LATERAL (
     SELECT max(r.created_at) AS latest, count(*) AS total FROM capture_revisions r
     WHERE (r.repository_id,r.session_id)=(s.repository_id,s.session_id)
 ) history
 WHERE s.repository_id=$1
), eligible AS (
 SELECT w.root_id, array_agg(w.session_id::text ORDER BY w.session_id) AS ids,
        max(w.latest) AS last_received, sum(w.total)::bigint AS revisions, count(*) AS window_count
 FROM windows w
 LEFT JOIN windows p ON p.session_id=w.previous_session_id
 LEFT JOIN capture_revisions r ON (r.repository_id,r.session_id,r.revision)=($1,w.previous_session_id,w.previous_revision)
 WHERE w.total>0
 GROUP BY w.root_id
 HAVING bool_or(w.session_id=w.root_id) AND max(w.latest)<$2 AND count(*)<=$3
 AND count(DISTINCT w.segment)=count(*)
 AND bool_and(w.started_at_text IS NOT NULL)
 AND (count(w.origin)=0 OR (count(w.origin)=count(*) AND min((w.origin->>'parts')::integer)=count(*) AND max((w.origin->>'parts')::integer)=count(*)))
 AND bool_and(w.previous_session_id IS NULL OR
       (p.root_id=w.root_id AND p.originator_id=w.originator_id AND p.segment=w.segment-1 AND r.digest=w.previous_digest
        AND p.started_at_text=w.started_at_text AND p.agent_name=w.agent_name
        AND p.country_id IS NOT DISTINCT FROM w.country_id AND p.task_id IS NOT DISTINCT FROM w.task_id
        AND p.origin-ARRAY['part','line_start','line_end','claims'] IS NOT DISTINCT FROM w.origin-ARRAY['part','line_start','line_end','claims']
        AND (w.origin IS NULL OR (p.origin->>'part')::integer+1=(w.origin->>'part')::integer)) IS TRUE)
 AND NOT EXISTS (
     SELECT 1 FROM windows other JOIN windows parent ON parent.session_id=other.previous_session_id
     WHERE parent.root_id=w.root_id AND other.root_id<>parent.root_id
 )
), bounded AS (
 SELECT *, sum(window_count) OVER (ORDER BY last_received,root_id) AS windows_used FROM eligible
)
SELECT root_id::text,ids,last_received,revisions FROM bounded
WHERE windows_used<=$3 ORDER BY last_received,root_id`

// CaptureRetention возвращает план или атомарно применяет точный предварительно просмотренный план.
// Блокировка репозитория синхронизируется с WithinAuthorized, включая импорт отложенных ревизий.
func (s *CaptureStore) CaptureRetention(ctx context.Context, repository string, before time.Time, limit int, expect string) (CaptureRetentionPlan, error) {
	before = before.UTC()
	if !identifier.Valid(repository) || before.IsZero() || !before.Before(time.Now()) || limit < 1 || limit > 250 {
		return CaptureRetentionPlan{}, ErrCaptureRetentionInvalid
	}
	if expect != "" {
		digest, err := hex.DecodeString(expect)
		if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != expect {
			return CaptureRetentionPlan{}, ErrCaptureRetentionInvalid
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CaptureRetentionPlan{}, err
	}
	defer tx.Rollback(ctx)

	if expect != "" {
		var locked bool
		err = tx.QueryRow(ctx, `SELECT true FROM repositories WHERE id=$1 FOR NO KEY UPDATE`, repository).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return CaptureRetentionPlan{}, ErrCaptureRetentionChanged
		}
		if err != nil {
			return CaptureRetentionPlan{}, err
		}
	}
	plan := CaptureRetentionPlan{RepositoryID: repository, Before: before, Limit: limit, Families: []CaptureRetentionItem{}}
	rows, err := tx.Query(ctx, captureRetentionCandidates, repository, before, limit)
	if err != nil {
		return CaptureRetentionPlan{}, err
	}
	plan.Families, err = pgx.AppendRows(plan.Families, rows, pgx.RowToStructByPos[CaptureRetentionItem])
	if err != nil {
		return CaptureRetentionPlan{}, err
	}
	for i := range plan.Families {
		plan.Families[i].LastReceived = plan.Families[i].LastReceived.UTC()
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return CaptureRetentionPlan{}, err
	}
	sum := sha256.Sum256(raw)
	plan.Fingerprint = hex.EncodeToString(sum[:])
	if expect != "" {
		if plan.Fingerprint != expect {
			return CaptureRetentionPlan{}, ErrCaptureRetentionChanged
		}
		if err = applyCaptureRetention(ctx, tx, plan); err != nil {
			return CaptureRetentionPlan{}, err
		}
		plan.Applied = true
	}
	return plan, tx.Commit(ctx)
}

func applyCaptureRetention(ctx context.Context, tx pgx.Tx, plan CaptureRetentionPlan) error {
	ids := make([]string, 0, plan.Limit)
	for _, f := range plan.Families {
		ids = append(ids, f.SessionIDs...)
	}
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO capture_retired_sessions(repository_id,session_id)
 SELECT $1,id::uuid FROM unnest($2::text[]) AS id`, plan.RepositoryID, ids)
	if err != nil {
		return err
	}
	removed, err := tx.Exec(ctx, `DELETE FROM capture_sessions WHERE repository_id=$1 AND session_id=ANY($2::text[]::uuid[])`, plan.RepositoryID, ids)
	if err != nil {
		return err
	}
	if removed.RowsAffected() != int64(len(ids)) {
		return ErrCaptureRetentionChanged
	}
	_, err = tx.Exec(ctx, `DELETE FROM outbox_events WHERE repository_id=$1
 AND event_type='capture.revision_recorded' AND payload->>'session_id'=ANY($2::text[])`, plan.RepositoryID, ids)
	return err
}
