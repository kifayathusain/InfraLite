package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func startTestConsole(t *testing.T) (string, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	dir := t.TempDir()
	origin := "http://" + address
	t.Setenv("INFRALITE_ADDR", address)
	t.Setenv("INFRALITE_ORIGIN", origin)
	t.Setenv("INFRALITE_MODE", "demo")
	t.Setenv("INFRALITE_NOTIFICATION_WEBHOOK", "")
	t.Setenv("INFRALITE_GCS_TOKEN_FILE", "")
	t.Setenv("INFRALITE_BACKUP_DIR", "")
	t.Setenv("INFRALITE_BACKUP_FILE_ROOT", "")
	t.Setenv("INFRALITE_DATA_DIR", dir)
	keyFile := filepath.Join(dir, "test-key")
	if err := platform.InitKey(keyFile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INFRALITE_MASTER_KEY_FILE", keyFile)
	t.Setenv("INFRALITE_COMPOSE_ROOT", dir)
	caddyDir := filepath.Join(dir, "caddy")
	if err := os.Mkdir(caddyDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caddyDir, "Caddyfile"), []byte("http://existing.test {\n\trespond \"fixture\"\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INFRALITE_CADDY_DIR", caddyDir)
	t.Setenv("INFRALITE_CADDY_HOST_DIR", "")
	t.Setenv("INFRALITE_CADDY_PROTECTED_HOSTS", "existing.test")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { stopped <- run(ctx, logger) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(12 * time.Second):
			t.Error("graceful shutdown timed out")
		}
	})
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(origin + "/api/v1/ready")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return origin, filepath.Join(dir, "bootstrap-token")
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("console did not become ready")
	return "", ""
}

func TestNativeStartup(t *testing.T) {
	origin, _ := startTestConsole(t)
	client := &http.Client{Timeout: 3 * time.Second}
	for path, want := range map[string]int{"/": 200, "/containers/example": 200, "/api/v1/health": 200, "/api/v1/ready": 200, "/api/v1/unknown": 404, "/api/v1/containers": 401} {
		resp, err := client.Get(origin + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: %d wanted %d", path, resp.StatusCode, want)
		}
		if resp.Header.Get("X-Request-ID") == "" {
			t.Errorf("%s: missing request ID", path)
		}
	}
}

func TestBrowserDemo(t *testing.T) {
	if os.Getenv("INFRALITE_TEST_BROWSER") != "1" {
		t.Skip("set INFRALITE_TEST_BROWSER=1 to run the Playwright demo journey")
	}
	origin, bootstrap := startTestConsole(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	args := []string{"node_modules/@playwright/test/cli.js", "test"}
	if os.Getenv("INFRALITE_TEST_ONLY_DEMO") == "1" {
		args = append(args, "tests/console.spec.ts")
	}
	cmd := exec.CommandContext(ctx, "node", args...)
	cmd.Dir = filepath.Join("..", "..", "web")
	cmd.Env = append(os.Environ(), "INFRALITE_TEST_BASE_URL="+origin, "INFRALITE_TEST_BOOTSTRAP_PATH="+bootstrap)
	output, err := cmd.CombinedOutput()
	fmt.Print(string(output))
	if err != nil {
		t.Fatal(err)
	}
}
