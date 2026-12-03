// workey-sessions administers the versioned PostgreSQL session store.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/clysnelzum/workey/internal/pool"
	"github.com/clysnelzum/workey/internal/sessionstore"
)

type store interface {
	Close() error
	Migrate(context.Context) error
	Import(context.Context, []pool.Session) error
	List(context.Context, bool) ([]sessionstore.Version, error)
	SetValid(context.Context, string, bool) error
}

type openStore func(string, string) (store, error)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr, func(driver, dsn string) (store, error) {
		return sessionstore.Open(driver, dsn)
	}); err != nil {
		fmt.Fprintln(os.Stderr, "workey-sessions:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, open openStore) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		return errors.New("expected command: migrate, import, list, or set-valid")
	}

	command, args := args[0], args[1:]
	if command == "import" {
		sessions, err := parseImport(args)
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			return errors.New("refusing to import an empty sessions file")
		}
		return withStore(ctx, getenv, open, func(s store) error {
			if err := s.Import(ctx, sessions); err != nil {
				return errors.New("session import failed")
			}
			return nil
		})
	}

	switch command {
	case "migrate":
		if len(args) != 0 {
			return errors.New("migrate takes no arguments")
		}
		return withStore(ctx, getenv, open, func(s store) error {
			if err := s.Migrate(ctx); err != nil {
				return errors.New("database migration failed")
			}
			return nil
		})
	case "list":
		valid, err := parseValidityFlag("list", args)
		if err != nil {
			return err
		}
		return withStore(ctx, getenv, open, func(s store) error {
			versions, err := s.List(ctx, valid)
			if err != nil {
				return errors.New("session listing failed")
			}
			if err := json.NewEncoder(stdout).Encode(versions); err != nil {
				return errors.New("could not encode session metadata")
			}
			return nil
		})
	case "set-valid":
		id, valid, err := parseSetValid(args)
		if err != nil {
			return err
		}
		return withStore(ctx, getenv, open, func(s store) error {
			if err := s.SetValid(ctx, id, valid); err != nil {
				return errors.New("could not update session validity")
			}
			return nil
		})
	default:
		return fmt.Errorf("unknown command %q", command)
	}
}

func withStore(ctx context.Context, getenv func(string) string, open openStore, fn func(store) error) error {
	if open == nil {
		return errors.New("session store is unavailable")
	}
	driver := strings.TrimSpace(getenv("WORKEY_SESSIONS_DRIVER"))
	dsn := strings.TrimSpace(getenv("WORKEY_SESSIONS_DSN"))
	if driver == "" {
		return errors.New("WORKEY_SESSIONS_DRIVER is required")
	}
	if dsn == "" {
		return errors.New("WORKEY_SESSIONS_DSN is required")
	}
	s, err := open(driver, dsn)
	if err != nil || s == nil {
		return errors.New("could not open session store")
	}
	defer s.Close() // Never expose driver errors, which may contain the DSN.
	return fn(s)
}

func parseImport(args []string) ([]pool.Session, error) {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	file := fs.String("file", "", "JSONL sessions file")
	if err := fs.Parse(args); err != nil {
		return nil, errors.New("usage: workey-sessions import --file FILE")
	}
	if fs.NArg() != 0 || strings.TrimSpace(*file) == "" {
		return nil, errors.New("usage: workey-sessions import --file FILE")
	}
	sessions, err := pool.LoadFile(*file)
	if err != nil {
		return nil, errors.New("could not read valid sessions from file")
	}
	return sessions, nil
}

func parseValidityFlag(command string, args []string) (bool, error) {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	raw := fs.String("valid", "", "true or false")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return false, fmt.Errorf("usage: workey-sessions %s --valid true|false", command)
	}
	return parseBool(*raw)
}

func parseSetValid(args []string) (string, bool, error) {
	fs := flag.NewFlagSet("set-valid", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("id", "", "session ID")
	raw := fs.String("valid", "", "true or false")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || strings.TrimSpace(*id) == "" {
		return "", false, errors.New("usage: workey-sessions set-valid --id ID --valid true|false")
	}
	valid, err := parseBool(*raw)
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(*id), valid, nil
}

func parseBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errors.New("--valid must be true or false")
	}
}
