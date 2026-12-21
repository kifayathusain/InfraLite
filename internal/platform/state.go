package platform

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

func OpenState(ctx context.Context, cfg Config) (*sql.DB, error) {
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return nil, fmt.Errorf("create INFRALITE_DATA_DIR %q: %w", cfg.DataDir, err)
	}
	path, err := filepath.Abs(filepath.Join(cfg.DataDir, "state.db"))
	if err != nil {
		return nil, fmt.Errorf("resolve INFRALITE_DATA_DIR: %w", err)
	}
	uri := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(path)}
	if filepath.IsAbs(path) && filepath.VolumeName(path) == "" {
		uri.Path = filepath.ToSlash(path)
	}
	q := url.Values{"_pragma": {"foreign_keys(ON)", "busy_timeout(5000)", "journal_mode(WAL)"}}
	uri.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("open INFRALITE_DATA_DIR %q: %w", cfg.DataDir, err)
	}
	db.SetMaxOpenConns(1)
	if err = migrate(ctx, db, cfg.Mode); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize INFRALITE_DATA_DIR %q (check permissions and mode): %w", cfg.DataDir, err)
	}
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB, mode string) error {
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, files)
	if err != nil {
		return err
	}
	if _, err = p.Up(ctx); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES ('mode',?) ON CONFLICT(key) DO NOTHING", mode); err != nil {
		return err
	}
	var saved string
	if err := db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='mode'").Scan(&saved); err != nil {
		return err
	}
	if saved != mode {
		return fmt.Errorf("state belongs to %s mode; select a separate data directory", saved)
	}
	return nil
}
