package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateRestartAndMode(t *testing.T) {
	ctx := context.Background()
	cfg := Config{DataDir: t.TempDir(), Mode: "demo"}
	db, err := OpenState(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO settings VALUES ('test','changed')"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = OpenState(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var value string
	if err := db.QueryRow("SELECT value FROM settings WHERE key='test'").Scan(&value); err != nil || value != "changed" {
		t.Fatalf("setting: %q %v", value, err)
	}
	var enabled int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&enabled); err != nil || enabled != 1 {
		t.Fatalf("foreign keys: %d %v", enabled, err)
	}
	db.Close()
	cfg.Mode = "local"
	if db, err := OpenState(ctx, cfg); err == nil {
		db.Close()
		t.Fatal("accepted demo state as local")
	}
	cfg.DataDir = filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(cfg.DataDir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenState(ctx, cfg); err == nil || !strings.Contains(err.Error(), "INFRALITE_DATA_DIR") {
		t.Fatalf("diagnostic: %v", err)
	}
}

func TestConfig(t *testing.T) {
	for _, tc := range []struct {
		env map[string]string
		ok  bool
	}{
		{nil, true},
		{map[string]string{"INFRALITE_MODE": "local"}, true},
		{map[string]string{"INFRALITE_MODE": "unrecognized"}, false},
		{map[string]string{"INFRALITE_ORIGIN": "http://example.test"}, false},
		{map[string]string{"INFRALITE_ADDR": ":8080", "INFRALITE_ORIGIN": "http://localhost:9090", "INFRALITE_CONTAINER_LOOPBACK": "1"}, true},
		{map[string]string{"INFRALITE_ADDR": ":8080", "INFRALITE_ORIGIN": "http://localhost:9090"}, false},
	} {
		_, err := ConfigFrom(func(key string) string { return tc.env[key] })
		if (err == nil) != tc.ok {
			t.Errorf("%v: %v", tc.env, err)
		}
	}
}
