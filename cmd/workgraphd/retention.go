package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"workgraph.local/platform/internal/platform/postgres"
	"workgraph.local/platform/internal/platform/runtimeconfig"
)

func retentionCommand(parent context.Context, args []string, out io.Writer) error {
	f := flag.NewFlagSet("retention", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	repository := f.String("repository", "", "Repository UUID")
	before := f.String("before", "", "Receive-time cutoff, RFC3339 with time zone")
	limit := f.Int("limit", 50, "Maximum number of session windows, 1–250")
	expect := f.String("expect", "", "Fingerprint of the reviewed plan; omit to preview without changes")
	f.Usage = func() {
		_, _ = io.WriteString(out, "Usage: gitmorad retention --repository <uuid> --before <RFC3339> [--limit 50] [--expect <fingerprint>]\n")
	}
	err := f.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	cutoff, timeErr := time.Parse(time.RFC3339, *before)
	if err != nil || timeErr != nil || f.NArg() != 0 {
		return postgres.ErrCaptureRetentionInvalid
	}
	dsn, err := runtimeconfig.Secret(runtimeconfig.DatabaseURL)
	if err != nil || dsn.Reveal() == "" {
		return errors.New("database connection is not configured")
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn.Reveal())
	if err != nil {
		return errors.New("database connection failed")
	}
	defer pool.Close()
	if err = postgres.VerifySchema(ctx, pool); err != nil {
		return errors.New("database schema is not ready")
	}
	plan, err := postgres.NewCaptureStore(pool).CaptureRetention(ctx, *repository, cutoff, *limit, *expect)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(plan)
}
