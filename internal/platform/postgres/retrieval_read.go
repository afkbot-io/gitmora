package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"workgraph.local/platform/internal/access"
	"workgraph.local/platform/internal/identifier"
	"workgraph.local/platform/internal/retrieval/domain"
)

// Authorize checks current scope before optional inference; Search checks it again
// after inference so a concurrent membership revocation cannot expose source text.
func (s *RetrievalStore) Authorize(ctx context.Context, p access.Principal, q domain.Query) error {
	return s.authorized(ctx, p, q.ProjectID, q.RepositoryID, func(pgx.Tx) error { return nil })
}

func (s *RetrievalStore) authorized(ctx context.Context, p access.Principal, project, repository string, fn func(pgx.Tx) error) error {
	if !identifier.Valid(p.UserID) || !identifier.Valid(project) || !p.AllowsProject(project) || (!p.Has(access.ReadCapture) && !p.Has(access.ReadIntegration)) {
		return access.ErrDenied
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Optional selectors have very different selectivity. A cached generic plan can
	// replace indexed evidence reads with broad scans; keep this local to this read.
	if _, err = tx.Exec(ctx, "SET LOCAL plan_cache_mode=force_custom_plan"); err != nil {
		return err
	}
	var role string
	err = tx.QueryRow(ctx, `SELECT locked_project_role($1,u.id) FROM users u WHERE u.id=$2 AND u.enabled FOR SHARE OF u`, project, p.UserID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return access.ErrDenied
	}
	if err != nil {
		return err
	}
	if !access.Allows(role, access.ReadCapture) {
		return access.ErrDenied
	}
	if repository != "" {
		var id string
		err = tx.QueryRow(ctx, `SELECT id::text FROM repositories WHERE id=$1 AND project_id=$2 FOR SHARE`, repository, project).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return access.ErrDenied
		}
		if err != nil {
			return err
		}
	}
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// eligibleSources is a security filter, not a post-ranking mask. Unavailable sources and
// wrong capabilities are excluded before ranking, LIMIT or source text return.
const baseSourceAccess = `j.project_id=$1 AND ((j.source_kind='capture' AND $2 AND catalog.project_id=j.project_id) OR(j.source_kind='code' AND $3 AND catalog.project_id=j.project_id AND fc.enabled AND NOT fc.blocked AND NOT fc.code_blocked AND fc.code_checked_at>now()-interval '10 minutes' AND cr.provider_available AND cc.confirmed_at IS NOT NULL AND cp.status='stored' AND cf.provider_base_url=catalog.gitlab_url AND cf.provider_project_id=catalog.gitlab_project_id))`
const baseSourceCurrent = `(j.source_kind='code' OR (j.source_kind='capture' AND cs.latest_revision=j.revision))`
const baseSourceJoins = `LEFT JOIN forge_connections fc ON fc.repository_id=j.repository_id
 LEFT JOIN commits cc ON cc.repository_id=j.repository_id AND cc.sha=j.code_sha
 LEFT JOIN forge_code_runs cr ON cr.repository_id=j.repository_id AND cr.sha=j.code_sha
 LEFT JOIN forge_code_paths cp ON cp.repository_id=j.repository_id AND cp.sha=j.code_sha AND cp.path=j.code_path
 LEFT JOIN forge_code_snapshots cf ON cf.repository_id=j.repository_id AND cf.sha=j.code_sha AND cf.path=j.code_path AND cf.digest=j.source_digest
 LEFT JOIN repositories catalog ON catalog.id=j.repository_id
 LEFT JOIN capture_sessions cs ON cs.repository_id=j.repository_id AND cs.session_id=j.session_id`

const sourceJoins = baseSourceJoins

const confirmedReferenceAccess = `(d.kind<>'code_reference' OR EXISTS(SELECT 1 FROM capture_revision_commits rc JOIN commits c ON c.repository_id=rc.repository_id AND c.sha=rc.sha WHERE rc.repository_id=j.repository_id AND rc.session_id=j.session_id AND rc.revision=j.revision AND c.confirmed_at IS NOT NULL))`

// Cast the optional parameter, preserving UUID column statistics and indexes.
var eligibleSources = `(` + baseSourceAccess + `) AND ($4::text='' OR j.repository_id=NULLIF($4,'')::uuid) AND ($5 OR ` + baseSourceCurrent + `)`

// Parameters 1..5 are the shared authorized source scope; matching/ranking use 6..12.
const sourceIdentityProjection = `j.source_kind,j.project_id,j.repository_id,j.session_id,j.revision,j.source_digest,j.code_sha,j.code_path,j.code_blob_id`

// Keep only identity, authorized source metadata and score in the materialized candidates;
// fetch wide source text only for the final bounded selection.
// Identical language alternatives have the same matches and score, but repeat ranking work.
// Materialize the single query row once, including when PostgreSQL chooses a generic plan.
var queryPrefix = retrievalQuery("plain", false)
var lexicalQueryPrefix = retrievalQuery("lexical", false)
var repeatedLexicalQueryPrefix = retrievalQuery("lexical_reuse", false)
var positionalLexicalQueryPrefix = retrievalQuery("lexical_positions", false)
var pathQueryPrefix = retrievalQuery("path", false)
var commitQueryPrefix = retrievalQuery("plain", true)
var commitLexicalQueryPrefix = retrievalQuery("lexical", true)
var commitPathQueryPrefix = retrievalQuery("path", true)
var snapshotQueryPrefix = retrievalQuery("snapshot", false)
var lexicalCandidatesQuery = retrievalStatement("lexical", false, true)
var semanticCandidatesQuery = retrievalStatement("semantic", false, true)
var commitLexicalCandidatesQuery = retrievalStatement("lexical", true, true)
var commitSemanticCandidatesQuery = retrievalStatement("semantic", true, true)

const searchTerms = `WITH forms AS (
 SELECT plainto_tsquery('simple',$8) AS simple_terms,plainto_tsquery('english',$8) AS english_terms,plainto_tsquery('russian',$8) AS russian_terms
 ), terms AS MATERIALIZED (
 SELECT simple_terms || CASE WHEN english_terms=simple_terms THEN ''::tsquery ELSE english_terms END
 || CASE WHEN russian_terms=simple_terms OR russian_terms=english_terms THEN ''::tsquery ELSE russian_terms END AS query FROM forms
 )`

const lexicalMatch = `(d.lexical@@(SELECT query FROM terms) OR (d.part_lexical IS NOT NULL AND d.part_lexical@@(SELECT query FROM terms)))`

// Нормализация 32 зависит только от итоговой оценки. Для ts_rank_cd
// достаточно сохранить позиции и веса лексем запроса. to_tsvector использует
// те же словари, что plainto_tsquery, и сохраняет все лексемы запроса.
const rankVector = `ts_delete(d.lexical,ARRAY(
 SELECT word FROM unnest(tsvector_to_array(d.lexical)) AS word
 WHERE NOT word=ANY(ARRAY(SELECT unnest(tsvector_to_array(
 to_tsvector('simple',$8)||to_tsvector('english',$8)||to_tsvector('russian',$8)
 ))))
 ))`

const titleMatch = `position(lower($8) IN lower(d.title_terms))>0`

// Проба ограничена первыми 128 совпадениями и выбирает план до чтения страницы.
// Если текст повторяется целиком, дешевле сравнить готовые хеши фрагментов.
var lexicalRankSample = strings.ReplaceAll(searchTerms, "$8", "$7") + `, sample_jobs AS MATERIALIZED (
 SELECT j.id FROM retrieval_jobs j ` + sourceJoins + `
 WHERE ` + eligibleSources + ` AND j.source_kind='capture' AND j.completed_at IS NOT NULL
 LIMIT 64
 ), sampled AS MATERIALIZED (
 SELECT d.content_digest,d.title_terms,d.lexical
 FROM sample_jobs j CROSS JOIN LATERAL (
 SELECT d.content_digest,d.title_terms,d.lexical,d.part_lexical
 FROM retrieval_chunks d WHERE d.job_id=j.id AND d.kind='session' AND d.indexed_at<=$6 LIMIT 8
 ) d WHERE ` + lexicalMatch + `
 LIMIT 128
 )
 SELECT CASE
 WHEN count(*)>=32 AND count(DISTINCT(content_digest,title_terms))*2<=count(*) THEN 'lexical_reuse'
 WHEN count(*)>=64 AND numnode((SELECT query FROM terms))>1 AND (
  SELECT count(*) FROM (SELECT DISTINCT ` + strings.ReplaceAll(rankVector+","+titleMatch, "$8", "$7") + ` FROM sampled d) keys
 )*4<=count(*) THEN 'lexical_positions'
 ELSE 'lexical' END
 FROM sampled`

// Resolve commit membership once per source before examining its message ranges. A
// correlated source-membership probe per chunk grows with unrelated chat history.
const commitCandidates = `, commit_sources AS MATERIALIZED (
 SELECT j.id,j.repository_id,j.session_id,j.revision,j.source_kind FROM retrieval_jobs j
 WHERE j.project_id=$1 AND ($4::text='' OR j.repository_id=NULLIF($4,'')::uuid)
 AND ((j.source_kind='code' AND j.code_sha=$6) OR (j.source_kind='capture' AND EXISTS(
 SELECT 1 FROM capture_revision_commits rc JOIN commits c ON (c.repository_id,c.sha)=(rc.repository_id,rc.sha)
 WHERE (rc.repository_id,rc.session_id,rc.revision)=(j.repository_id,j.session_id,j.revision) AND rc.sha=$6 AND c.confirmed_at IS NOT NULL)))
 ), commit_matches AS MATERIALIZED (
 SELECT d.id FROM commit_sources source JOIN retrieval_chunks d ON d.job_id=source.id
 WHERE source.source_kind='code' OR (d.metadata->>'relation'='git_ai_reported' AND d.metadata->>'reported_commit'=$6)
 OR EXISTS(SELECT 1 FROM capture_commit_ranges message_range
 WHERE (message_range.repository_id,message_range.session_id,message_range.revision)=(source.repository_id,source.session_id,source.revision) AND message_range.sha=$6
 AND CASE WHEN d.part ~ '^messages/[0-9]{1,4}$' THEN substring(d.part FROM 10)::integer>=message_range.start_message AND substring(d.part FROM 10)::integer<message_range.end_message ELSE false END)
 )`

// Match chunks through the two GIN indexes, then rank only authorized rows. Select one
// chunk per source part and load source text only for the final bounded page.
func retrievalQuery(mode string, commitScoped bool) string {
	return retrievalStatement(mode, commitScoped, false)
}

func retrievalStatement(mode string, commitScoped, candidatesOnly bool) string {
	semantic := mode == "semantic"
	reuseRank := mode == "lexical_reuse"
	reusePositions := mode == "lexical_positions"
	lexical := mode == "lexical" || reuseRank || reusePositions
	candidates := ""
	vectorScores := ""
	chunks := "retrieval_chunks d"
	sourceJob := "d.job_id"
	if reusePositions {
		// В широком запросе сразу читаем поля ранжирования из поиска по GIN.
		// Повторное чтение фрагмента по первичному ключу нужно только для страницы.
		candidates = `, lexical_matches AS MATERIALIZED (
 SELECT d.id,d.job_id,d.part,d.kind,d.metadata,d.indexed_at,d.lexical,d.title_terms
 FROM retrieval_chunks d WHERE ` + lexicalMatch + `
 )`
		chunks = "lexical_matches d"
	} else if lexical {
		// Avoid repeating a project-wide GIN scan for every job when index statistics are stale.
		candidates = `, lexical_matches AS MATERIALIZED (
 SELECT d.id,d.job_id FROM retrieval_chunks d WHERE ` + lexicalMatch + `
 )`
		chunks = "lexical_matches hit JOIN retrieval_chunks d ON d.id=hit.id"
		sourceJob = "hit.job_id"
	} else if mode == "path" {
		candidates = ", paths AS MATERIALIZED (SELECT job_id,part FROM retrieval_chunks WHERE file_paths@>ARRAY[$11::text])"
		chunks = "paths candidates JOIN retrieval_chunks d ON (d.job_id,d.part)=(candidates.job_id,candidates.part)"
	}
	if semantic {
		// Materialize distances once for the authorized jobs/profile. Keeping this
		// scan separate from lexical matches avoids random vector reads per match.
		vectorScores = `, vector_scores AS MATERIALIZED (
 SELECT embedding.chunk_id AS id,1-(embedding.embedding OPERATOR(public.<=>) $21::public.vector) AS similarity
 FROM retrieval_embeddings embedding JOIN retrieval_chunks d ON d.id=embedding.chunk_id JOIN authorized_jobs j ON j.id=d.job_id
 WHERE embedding.profile=$22 AND embedding.completed_at<=COALESCE($16::timestamptz,transaction_timestamp())
 AND (COALESCE(cardinality($7::text[]),0)=0 OR d.kind=ANY($7::text[]))
 )`
		chunks = "vector_scores embedding JOIN retrieval_chunks d ON d.id=embedding.id"
	}

	if commitScoped {
		candidates = commitCandidates + candidates
		chunks += " JOIN commit_matches commit_hits ON commit_hits.id=d.id"
	}
	ranking := `ranked AS (SELECT *,row_number() OVER(PARTITION BY job_id,part ORDER BY score DESC,id) AS position FROM allowed)`
	matchFilter := ""
	if semantic {
		matchFilter = " AND embedding.similarity>=0.35"
	}

	if mode == "snapshot" {
		candidates = `, snapshot_positions AS MATERIALIZED (SELECT * FROM jsonb_to_recordset($21::jsonb) AS p(id text,score double precision))`
		chunks = `snapshot_positions snapshot JOIN retrieval_chunks d ON d.id=snapshot.id`
	}
	score := `CASE WHEN $8::text='' THEN CASE d.kind WHEN 'session' THEN 0.4 ELSE 0.2 END
 ELSE (CASE WHEN numnode(terms.query)=1 THEN ts_rank(d.lexical,terms.query,32) ELSE ts_rank_cd(d.lexical,terms.query,32) END)+(CASE WHEN ` + titleMatch + ` THEN 1.0 ELSE 0.0 END) END::double precision`
	if mode == "snapshot" {
		score = "snapshot.score"
	} else if semantic {
		score = "embedding.similarity"
	}
	const projection = `d.id,d.job_id,d.part,j.source_observed_at AS observed_at,`
	candidateName := "allowed"
	candidateScore := score + " AS score"
	joinTerms := " CROSS JOIN terms"
	scoring := ""
	if reusePositions {
		candidateName = "matched"
		candidateScore = rankVector + " AS rank_vector," + titleMatch + " AS title_match"
		joinTerms = ""
		scoring = `, first_scores AS (
 SELECT id,job_id,part,observed_at,rank_vector,title_match,
 CASE WHEN row_number() OVER score_group=1 THEN (
  ts_rank_cd(rank_vector,(SELECT query FROM terms),32)+CASE WHEN title_match THEN 1.0 ELSE 0.0 END
 )::double precision END AS group_score
 FROM matched WINDOW score_group AS (PARTITION BY rank_vector,title_match)
 ), allowed AS (
 SELECT id,job_id,part,observed_at,max(group_score) OVER (PARTITION BY rank_vector,title_match) AS score
 FROM first_scores
 )`
	} else if reuseRank {
		candidateName = "matched"
		candidateScore = "d.content_digest,d.title_terms"
		joinTerms = ""
		// Indexed terms are deterministic functions of the content and title terms.
		scoring = `, rank_keys AS (
 SELECT matched.*,row_number() OVER(PARTITION BY content_digest,title_terms ORDER BY id) AS score_position
 FROM matched
 ), allowed AS (
 SELECT k.id,k.job_id,k.part,k.observed_at,
 max(CASE WHEN k.score_position=1 THEN (
  SELECT ` + score + ` FROM retrieval_chunks d CROSS JOIN terms WHERE d.id=k.id
 ) END) OVER(PARTITION BY k.content_digest,k.title_terms) AS score
 FROM rank_keys k
 )`
	}

	statement := searchTerms + `,
 authorized_jobs AS MATERIALIZED (
 SELECT j.id,` + sourceIdentityProjection + `,j.source_observed_at,cs.latest_revision
 FROM retrieval_jobs j ` + sourceJoins + `
 WHERE ` + eligibleSources + ` AND j.completed_at IS NOT NULL
 AND ($10::text='' OR j.id=(SELECT target.job_id FROM retrieval_chunks target WHERE target.id=$10))
 AND ($12::text='' OR (j.source_kind='capture' AND j.session_id=NULLIF($12,'')::uuid))
 )` + vectorScores + candidates + `, ` + candidateName + ` AS MATERIALIZED (
 SELECT ` + projection + candidateScore + `
 FROM ` + chunks + ` JOIN authorized_jobs j ON j.id=` + sourceJob + joinTerms + `
 WHERE d.indexed_at<=COALESCE($16::timestamptz,transaction_timestamp())` + matchFilter + `
 AND (COALESCE(cardinality($7::text[]),0)=0 OR d.kind=ANY($7::text[]))
 AND ($10::text='' OR d.id=$10)
 AND ($11::text='' OR EXISTS(SELECT 1 FROM retrieval_chunks paths WHERE paths.job_id=d.job_id AND paths.part=d.part AND cardinality(paths.file_paths)>0 AND paths.file_paths@>ARRAY[$11::text]))
 AND ($13::text='' OR lower(d.metadata->>'agent')=$13)
 AND ($14::text='' OR lower(d.metadata->>'model')=$14 OR lower((d.metadata->>'provider')||'/'||(d.metadata->>'model'))=$14)
 AND ($15::text='' OR d.metadata->>'role'=$15)
 AND ` + confirmedReferenceAccess + `
 AND ($6::text='' OR j.code_sha=$6 OR EXISTS(
 SELECT 1 FROM capture_revision_commits rc JOIN commits c ON c.repository_id=rc.repository_id AND c.sha=rc.sha
 WHERE rc.repository_id=j.repository_id AND rc.session_id=j.session_id AND rc.revision=j.revision AND rc.sha=$6 AND c.confirmed_at IS NOT NULL
 AND ((d.metadata->>'relation'='git_ai_reported' AND d.metadata->>'reported_commit'=$6) OR EXISTS(SELECT 1 FROM capture_commit_ranges message_range
 WHERE (message_range.repository_id,message_range.session_id,message_range.revision,message_range.sha)=(rc.repository_id,rc.session_id,rc.revision,rc.sha)
 AND CASE WHEN d.part ~ '^messages/[0-9]{1,4}$' THEN substring(d.part FROM 10)::integer>=message_range.start_message AND substring(d.part FROM 10)::integer<message_range.end_message ELSE false END))))
 )` + scoring + `, ` + ranking + `, selected AS (
 SELECT * FROM ranked WHERE position=1
 AND (NOT $17::boolean OR score<$18::double precision OR(score=$18 AND(observed_at<$19::timestamptz OR(observed_at=$19 AND id>$20::text))))
 ORDER BY score DESC,observed_at DESC,id LIMIT $9
 )`
	if candidatesOnly {
		return statement + ` SELECT id,score,job_id,part,observed_at FROM selected ORDER BY score DESC,observed_at DESC,id`
	}
	return statement + `
 SELECT s.id,d.kind,d.part,d.start_rune,d.end_rune,d.title,d.content,d.content_digest,
 j.source_kind,j.project_id::text,COALESCE(j.repository_id::text,''),COALESCE(j.session_id::text,''),COALESCE(j.revision,0),j.source_digest,COALESCE(j.code_sha,''),COALESCE(j.code_path,''),COALESCE(j.code_blob_id,''),d.line_start,d.line_end,
 CASE WHEN j.source_kind='capture' THEN j.latest_revision=j.revision ELSE true END,s.observed_at,d.indexed_at,s.score,
 CASE WHEN j.source_kind='code' THEN ARRAY[j.code_sha] ELSE ARRAY(SELECT c.sha FROM capture_revision_commits rc JOIN commits c ON c.repository_id=rc.repository_id AND c.sha=rc.sha WHERE rc.repository_id=j.repository_id AND rc.session_id=j.session_id AND rc.revision=j.revision AND c.confirmed_at IS NOT NULL ORDER BY c.sha LIMIT 16) END,
 CASE WHEN j.source_kind='code' THEN 1 ELSE (SELECT count(*) FROM capture_revision_commits rc JOIN commits c ON c.repository_id=rc.repository_id AND c.sha=rc.sha WHERE rc.repository_id=j.repository_id AND rc.session_id=j.session_id AND rc.revision=j.revision AND c.confirmed_at IS NOT NULL) END,
 d.metadata,CASE WHEN $11::text<>'' THEN ARRAY[$11::text] ELSE COALESCE(paths.file_paths[1:8],'{}'::text[]) END,COALESCE(cardinality(paths.file_paths),0)
 FROM selected s JOIN retrieval_chunks d ON d.id=s.id JOIN authorized_jobs j ON j.id=s.job_id
 LEFT JOIN retrieval_chunks paths ON paths.job_id=d.job_id AND paths.part=d.part AND cardinality(paths.file_paths)>0
 ORDER BY s.score DESC,s.observed_at DESC,s.id`
}

// readChunks returns only the authorized bounded candidates with their exact source identity.
func readChunks(ctx context.Context, tx pgx.Tx, p access.Principal, q domain.Query, id string) ([]domain.Hit, error) {
	statement := queryPrefix
	if q.Terms != "" {
		statement = lexicalQueryPrefix
	} else if q.FilePath != "" {
		statement = pathQueryPrefix
	}
	if q.CommitSHA != "" {
		statement = commitQueryPrefix
		if q.Terms != "" {
			statement = commitLexicalQueryPrefix
		} else if q.FilePath != "" {
			statement = commitPathQueryPrefix
		}
	}
	if q.Snapshot != nil {
		statement = snapshotQueryPrefix
	} else if statement == lexicalQueryPrefix && q.SessionID == "" && q.FilePath == "" &&
		q.Agent == "" && q.Model == "" && q.Role == "" && len(q.Kinds) == 0 {
		var mode string
		err := tx.QueryRow(ctx, lexicalRankSample, q.ProjectID, p.Has(access.ReadCapture),
			p.Has(access.ReadIntegration), q.RepositoryID, q.History, q.ReadAt, q.Terms).Scan(&mode)
		if err != nil {
			return nil, err
		}
		switch mode {
		case "lexical_reuse":
			statement = repeatedLexicalQueryPrefix
		case "lexical_positions":
			statement = positionalLexicalQueryPrefix
		}
	}
	rows, err := tx.Query(ctx, statement, retrievalArgs(p, q, id)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Hit{}
	for rows.Next() {
		var hit domain.Hit
		var metadata []byte
		dest := []any{&hit.ID, &hit.Kind, &hit.Part, &hit.Start, &hit.End, &hit.Title, &hit.Content, &hit.ContentDigest}
		dest = append(dest, sourceDest(&hit.Source)...)
		dest = append(dest, &hit.LineStart, &hit.LineEnd, &hit.Current, &hit.ObservedAt, &hit.IndexedAt, &hit.Score, &hit.ConfirmedCommits, &hit.ConfirmedCount)
		dest = append(dest, &metadata, &hit.FilePaths, &hit.FilePathCount)
		if err = rows.Scan(dest...); err != nil {
			return nil, err
		}
		if json.Unmarshal(metadata, &hit.Metadata) != nil || hit.Metadata.Validate() != nil || hit.Source.Validate() != nil || domain.Hash([]byte(hit.Content)) != hit.ContentDigest || len([]rune(hit.Content)) != hit.End-hit.Start {
			return nil, errors.New("invalid retrieval projection")
		}
		result = append(result, hit)
	}
	return result, rows.Err()
}

func retrievalArgs(p access.Principal, q domain.Query, id string) []any {
	after := domain.SearchCursor{}
	if q.After != nil {
		after = *q.After
	}
	var cutoff any
	if !q.ReadAt.IsZero() {
		cutoff = q.ReadAt
	}
	args := []any{q.ProjectID, p.Has(access.ReadCapture), p.Has(access.ReadIntegration), q.RepositoryID, q.History, q.CommitSHA, q.Kinds, q.Terms, q.Limit + 1, id, q.FilePath, q.SessionID, q.Agent, q.Model, q.Role, cutoff, q.After != nil, after.Score, after.ObservedAt, after.ID}
	if len(q.Vector) > 0 {
		raw, _ := json.Marshal(q.Vector)
		args = append(args, string(raw), q.SemanticProfile)
	}
	if q.Snapshot != nil {
		raw, _ := json.Marshal(q.Snapshot)
		args = append(args[:20], string(raw))
	}
	return args
}

// searchCandidate retains only identity, grouping, score and tie-breaking time.
type searchCandidate struct {
	domain.SearchPosition
	jobID      string
	part       string
	observedAt time.Time
}

// readSearchCandidates ranks each lane independently, then fuses at most 400
// authorized parts. Keeping vector and text plans separate avoids a broad UNION
// forcing repeated random chunk/vector reads during historical backfill.
func readSearchCandidates(ctx context.Context, tx pgx.Tx, p access.Principal, q domain.Query) ([]domain.SearchPosition, error) {
	statements := []string{semanticCandidatesQuery}
	if q.CommitSHA != "" {
		statements[0] = commitSemanticCandidatesQuery
	}
	if q.Engine != "semantic" {
		lexical := lexicalCandidatesQuery
		if q.CommitSHA != "" {
			lexical = commitLexicalCandidatesQuery
		}
		statements = append([]string{lexical}, statements...)
	}
	combined := make(map[string]searchCandidate)
	for _, statement := range statements {
		lane, err := readSearchLane(ctx, tx, p, q, statement)
		if err != nil {
			return nil, err
		}
		for i, candidate := range lane {
			key := candidate.jobID + "/" + candidate.part
			score := 1.0 / float64(61+i)
			if previous, exists := combined[key]; exists {
				previous.Score += score
				combined[key] = previous
			} else {
				candidate.Score = score
				combined[key] = candidate
			}
		}
	}
	ranked := make([]searchCandidate, 0, len(combined))
	for _, candidate := range combined {
		ranked = append(ranked, candidate)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].Score != ranked[j].Score {
			return ranked[i].Score > ranked[j].Score
		}
		if !ranked[i].observedAt.Equal(ranked[j].observedAt) {
			return ranked[i].observedAt.After(ranked[j].observedAt)
		}
		return ranked[i].ID < ranked[j].ID
	})
	result := make([]domain.SearchPosition, 0, len(ranked))
	for _, candidate := range ranked {
		result = append(result, candidate.SearchPosition)
	}
	return result, nil
}

func readSearchLane(ctx context.Context, tx pgx.Tx, p access.Principal, q domain.Query, statement string) ([]searchCandidate, error) {
	q.Limit = 199 // retrieval statements request limit+1; each RRF lane is bounded to 200.
	args := retrievalArgs(p, q, "")
	if statement == lexicalCandidatesQuery || statement == commitLexicalCandidatesQuery {
		args = args[:20]
	}
	rows, err := tx.Query(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []searchCandidate{}
	for rows.Next() {
		var candidate searchCandidate
		if err = rows.Scan(&candidate.ID, &candidate.Score, &candidate.jobID, &candidate.part, &candidate.observedAt); err != nil {
			return nil, err
		}
		if !domain.Digest(candidate.ID) || !(candidate.Score >= 0) || len(result) >= 200 {
			return nil, domain.ErrInvalid
		}
		result = append(result, candidate)
	}
	return result, rows.Err()
}

// Search prefilters project/capabilities/source availability, then ranks and bounds source text.
func (s *RetrievalStore) Search(ctx context.Context, p access.Principal, q domain.Query) (domain.Result, error) {
	result := domain.Result{Items: []domain.Hit{}, SearchMode: q.Engine, SemanticProfile: q.SemanticProfile}
	if q.Terms != "" || q.PrefixText != "" {
		// Ожидающие полнотекстовые запросы оставляют пул доступным для коротких чтений.
		select {
		case s.searchSlots <- struct{}{}:
			defer func() { <-s.searchSlots }()
		case <-ctx.Done():
			return result, ctx.Err()
		}
	}
	if result.SearchMode == "" {
		result.SearchMode = "lexical"
	}
	if q.SemanticProfile != "" {
		result.CandidateWindow = 200
	}
	err := s.authorized(ctx, p, q.ProjectID, q.RepositoryID, func(tx pgx.Tx) error {
		if q.After != nil {
			q.ReadAt = q.After.IndexedBefore
		} else if err := tx.QueryRow(ctx, "SELECT transaction_timestamp()").Scan(&q.ReadAt); err != nil {
			return err
		}

		if q.CommitPrefix != "" && q.After != nil && q.After.Literal {
			q.Terms = domain.Terms(q.PrefixText)
		} else if q.CommitPrefix != "" && q.After != nil && q.After.ResolvedCommitSHA != "" {
			q.CommitSHA = q.After.ResolvedCommitSHA
			result.ResolvedCommitSHA = q.CommitSHA
		} else if q.CommitPrefix != "" {
			rows, err := tx.Query(ctx, `SELECT DISTINCT sha FROM (SELECT c.sha FROM retrieval_jobs j `+sourceJoins+` JOIN capture_revision_commits rc ON j.source_kind='capture' AND (rc.repository_id,rc.session_id,rc.revision)=(j.repository_id,j.session_id,j.revision) JOIN commits c ON (c.repository_id,c.sha)=(rc.repository_id,rc.sha) AND c.confirmed_at IS NOT NULL WHERE `+eligibleSources+` AND starts_with(c.sha,$6) UNION ALL SELECT j.code_sha AS sha FROM retrieval_jobs j `+sourceJoins+` WHERE `+eligibleSources+` AND j.source_kind='code' AND starts_with(j.code_sha,$6)) scoped ORDER BY sha LIMIT 2`, q.ProjectID, p.Has(access.ReadCapture), p.Has(access.ReadIntegration), q.RepositoryID, q.History, q.CommitPrefix)
			if err != nil {
				return err
			}
			matches := []string{}
			for rows.Next() {
				var sha string
				if err = rows.Scan(&sha); err != nil {
					rows.Close()
					return err
				}
				matches = append(matches, sha)
			}
			rows.Close()
			if err = rows.Err(); err != nil {
				return err
			}
			if len(matches) > 1 {
				return domain.ErrAmbiguous
			}
			if len(matches) == 0 {
				if q.PrefixText == "" {
					return domain.ErrNotFound
				}
				q.Terms = domain.Terms(q.PrefixText)
			} else {
				q.CommitSHA = matches[0]
				result.ResolvedCommitSHA = q.CommitSHA
			}
		}
		snapshotID := ""
		readQuery := q
		if q.SemanticProfile != "" {
			if q.After == nil {
				var err error
				readQuery.Snapshot, err = readSearchCandidates(ctx, tx, p, q)
				if err != nil {
					return err
				}
				if len(readQuery.Snapshot) > q.Limit {
					snapshotID, err = saveSearchSnapshot(ctx, tx, p, q, readQuery.Snapshot)
					if err != nil {
						return err
					}
				}
			} else {
				var err error
				readQuery.Snapshot, err = loadSearchSnapshot(ctx, tx, p, q)
				if err != nil {
					return err
				}
				snapshotID = q.After.SnapshotID
			}
		}
		items, err := readChunks(ctx, tx, p, readQuery, "")
		if err != nil {
			return err
		}
		if len(items) > q.Limit {
			result.HasMore = true
			items = items[:q.Limit]
			last := items[len(items)-1]
			result.Next = &domain.SearchCursor{SnapshotID: snapshotID, SearchMode: q.Engine, SemanticProfile: q.SemanticProfile, VectorDigest: q.VectorDigest, QueryDigest: q.Fingerprint(), IndexedBefore: q.ReadAt, Score: last.Score, ObservedAt: last.ObservedAt, ID: last.ID, ResolvedCommitSHA: result.ResolvedCommitSHA, Literal: q.CommitPrefix != "" && q.CommitSHA == ""}
		}
		result.Items = items
		if q.SemanticProfile != "" {
			// Availability is a job property. Check its provider/catalog joins once
			// per job, rather than repeating them for every retained text fragment.
			if err := tx.QueryRow(ctx, `WITH authorized_jobs AS MATERIALIZED (
 SELECT j.id FROM retrieval_jobs j `+sourceJoins+` WHERE `+eligibleSources+` AND j.completed_at IS NOT NULL
 ) SELECT count(*) FILTER(WHERE embedding.completed_at IS NULL),count(*) FILTER(WHERE embedding.last_error_code IS NOT NULL)
 FROM authorized_jobs j JOIN retrieval_chunks d ON d.job_id=j.id
 LEFT JOIN retrieval_embeddings embedding ON embedding.chunk_id=d.id AND embedding.profile=$6 WHERE d.indexed_at<=$7`, q.ProjectID, p.Has(access.ReadCapture), p.Has(access.ReadIntegration), q.RepositoryID, q.History, q.SemanticProfile, q.ReadAt).Scan(&result.SemanticPending, &result.SemanticFailed); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE j.last_error_code IS NOT NULL) FROM retrieval_jobs j `+sourceJoins+` WHERE `+eligibleSources+` AND (j.completed_at IS NULL OR j.projection_version<2)`, q.ProjectID, p.Has(access.ReadCapture), p.Has(access.ReadIntegration), q.RepositoryID, q.History).Scan(&result.PendingSources, &result.FailedSources)
	})
	return result, err
}

// Get rechecks capability, membership and live source availability for every exact citation.
func (s *RetrievalStore) Get(ctx context.Context, p access.Principal, id string) (domain.Hit, error) {
	var result domain.Hit
	if !domain.Digest(id) {
		return result, domain.ErrInvalid
	}
	var project string
	err := s.pool.QueryRow(ctx, `SELECT j.project_id::text FROM retrieval_chunks d JOIN retrieval_jobs j ON j.id=d.job_id JOIN effective_memberships m ON m.project_id=j.project_id AND m.user_id=$2 JOIN users u ON u.id=m.user_id AND u.enabled WHERE d.id=$1`, id, p.UserID).Scan(&project)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, domain.ErrNotFound
	}
	if err != nil {
		return result, err
	}
	err = s.authorized(ctx, p, project, "", func(tx pgx.Tx) error {
		items, err := readChunks(ctx, tx, p, domain.Query{ProjectID: project, History: true, Limit: 1}, id)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return domain.ErrNotFound
		}
		result = items[0]
		return nil
	})
	return result, err
}
