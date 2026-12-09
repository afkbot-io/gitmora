package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	directory "workgraph.local/platform/internal/directory/domain"
	"workgraph.local/platform/internal/identifier"
	identity "workgraph.local/platform/internal/identity/domain"
	"workgraph.local/platform/internal/platform/postgres"
)

func setUserPassword(parent context.Context, args []string, out io.Writer) error {
	const usage = "Usage: gitmorad users set-password --user-id <Gitmora user UUID> --username <login>"
	flags := flag.NewFlagSet("users set-password", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	user := flags.String("user-id", "", "An existing Gitmora user ID")
	name := flags.String("username", "", "Local Gitmora login name")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(out, usage)
		return err
	} else if err != nil || flags.NArg() != 0 || !identifier.Valid(*user) {
		return errors.New(usage)
	}
	username, err := directory.Username(*name)
	if err != nil {
		return errors.New("invalid Gitmora username")
	}

	password, err := readUserPassword(identity.MinPasswordCharacters)
	if err != nil {
		return err
	}
	digest, err := identity.NewPasswordDigest(password)
	clear(password)
	if errors.Is(err, identity.ErrInvalid) {
		return fmt.Errorf("password must be at least %d characters and at most %d UTF-8 bytes", identity.MinPasswordCharacters, identity.MaxPasswordBytes)
	}
	if err != nil {
		return errors.New("could not hash password")
	}
	defer clear(digest)
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	pool, err := usersDatabase(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	err = postgres.NewIdentityStore(pool).SetPassword(ctx, *user, username, digest)
	if errors.Is(err, identity.ErrConflict) {
		return errors.New("an active Gitmora user and an available login name are required")
	}
	if err != nil {
		return errors.New("could not set local password")
	}
	return json.NewEncoder(out).Encode(struct {
		Status   string `json:"status"`
		UserID   string `json:"user_id"`
		Username string `json:"username"`
	}{"password_set", *user, username})
}
