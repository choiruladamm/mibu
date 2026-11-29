// Command admin provides operational CLI commands for the Mibu backend.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
	"github.com/choiruladamm/mibu/apps/backend/internal/db"
)

const commandTimeout = 15 * time.Second

const usageText = `mibu admin CLI

Usage:
  admin <command> [flags]

Commands:
  create-qa        --email <email> --password <password>
  set-qa-password  --email <email> --password <password>
  revoke-sessions  --email <email>
`

func main() {
	os.Exit(runMain())
}

func runMain() int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Getenv("DATABASE_URL"), os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "admin: %v\n", err)
		return 1
	}

	return 0
}

func run(
	ctx context.Context,
	args []string,
	databaseURL string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := fmt.Fprint(stdout, usageText)

		return err
	}

	cmd := args[0]
	cmdArgs := args[1:]

	switch cmd {
	case "create-qa":
		return runQAEmailPassword(
			ctx,
			cmd,
			cmdArgs,
			databaseURL,
			stdout,
			stderr,
			auth.CreateQAUser,
			"created qa user id=%s email=%s\n",
		)
	case "set-qa-password":
		return runQAEmailPassword(
			ctx,
			cmd,
			cmdArgs,
			databaseURL,
			stdout,
			stderr,
			func(c context.Context, pool *pgxpool.Pool, email, password string) (db.User, error) {
				return auth.SetQAPassword(c, pool, email, password)
			},
			"updated password for qa user id=%s email=%s\n",
		)
	case "revoke-sessions":
		return runRevokeSessions(ctx, cmdArgs, databaseURL, stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func runQAEmailPassword(
	ctx context.Context,
	cmdName string,
	args []string,
	databaseURL string,
	stdout io.Writer,
	stderr io.Writer,
	action func(context.Context, *pgxpool.Pool, string, string) (db.User, error),
	outputFormat string,
) error {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		email    string
		password string
	)

	fs.StringVar(&email, "email", "", "QA account email address")
	fs.StringVar(&password, "password", "", "QA account password")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if strings.TrimSpace(email) == "" || password == "" {
		return fmt.Errorf("%s requires --email and --password", cmdName)
	}

	cmdCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	pool, err := openPool(cmdCtx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	user, err := action(cmdCtx, pool, email, password)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(stdout, outputFormat, user.ID, user.Email)

	return err
}

func runRevokeSessions(
	ctx context.Context,
	args []string,
	databaseURL string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	fs := flag.NewFlagSet("revoke-sessions", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var email string

	fs.StringVar(&email, "email", "", "account email address")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if strings.TrimSpace(email) == "" {
		return errors.New("revoke-sessions requires --email")
	}

	cmdCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	pool, err := openPool(cmdCtx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	revoked, err := auth.RevokeUserSessionsByEmail(cmdCtx, pool, email)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(stdout, "revoked %d session(s) for %s\n", revoked, strings.ToLower(strings.TrimSpace(email)))

	return err
}

func openPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	url := strings.TrimSpace(databaseURL)
	if url == "" {
		return nil, errors.New("database url is required")
	}

	pool, err := db.Open(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	return pool, nil
}
