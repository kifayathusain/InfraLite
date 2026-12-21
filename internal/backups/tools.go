package backups

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/kifayathusain/InfraLite/internal/postgres"
)

type Tools interface {
	Version(context.Context) (string, int, error)
	Dump(context.Context, postgres.BackupSource, io.Writer) error
	List(context.Context, string) error
	Restore(context.Context, postgres.BackupSource, string) error
}
type CLI struct{}

var versionPattern = regexp.MustCompile(`\(PostgreSQL\) ([0-9]+)(?:\.[0-9]+)*`)

func (CLI) Version(ctx context.Context) (string, int, error) {
	version, major, err := clientVersion(ctx, "pg_dump")
	if err != nil {
		return "", 0, err
	}
	_, restoreMajor, err := clientVersion(ctx, "pg_restore")
	if err != nil {
		return "", 0, err
	}
	if major != restoreMajor {
		return "", 0, errors.New("PostgreSQL tools have different major versions")
	}
	return version, major, nil
}

func clientVersion(ctx context.Context, executable string) (string, int, error) {
	value, err := exec.CommandContext(ctx, executable, "--version").Output()
	if err != nil {
		return "", 0, errors.New("PostgreSQL client tools unavailable")
	}
	match := versionPattern.FindStringSubmatch(string(value))
	if len(match) != 2 {
		return "", 0, errors.New("unknown PostgreSQL tool version")
	}
	major, err := strconv.Atoi(match[1])
	if err != nil || major <= 0 {
		return "", 0, errors.New("unknown PostgreSQL tool version")
	}
	return strings.TrimSpace(string(value)), major, nil
}
func tool(ctx context.Context, name string, source postgres.BackupSource, output io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	// Do not inherit libpq options or pass secrets in command arguments.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "PG") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "PGHOST="+source.Host, "PGPORT="+strconv.Itoa(source.Port), "PGUSER="+source.User, "PGDATABASE="+source.Database, "PGPASSWORD="+source.Password, "PGSSLMODE="+source.TLS, "PGCONNECT_TIMEOUT=5")
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: check tool availability, permissions, free space and connectivity", name)
	}
	return nil
}
func (CLI) Dump(ctx context.Context, s postgres.BackupSource, w io.Writer) error {
	return tool(ctx, "pg_dump", s, w, "--format=custom", "--compress=6", "--no-password", "--lock-wait-timeout=5000")
}
func (CLI) List(ctx context.Context, path string) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	return tool(ctx, "pg_restore", postgres.BackupSource{}, io.Discard, "--list", "--", absolute)
}
func (CLI) Restore(ctx context.Context, s postgres.BackupSource, path string) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	// A fixed connection string selects a database; actual endpoint comes from environment.
	return tool(ctx, "pg_restore", s, io.Discard, "--exit-on-error", "--single-transaction", "--no-owner", "--no-privileges", "--no-password", "--dbname=connect_timeout=5", "--", absolute)
}
