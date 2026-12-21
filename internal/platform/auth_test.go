package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestBootstrapTokenStartupLog(t *testing.T) {
	for _, tc := range []struct {
		name, mode, logToken string
		wantToken            bool
	}{
		{name: "demo Compose", mode: "demo", logToken: "1", wantToken: true},
		{name: "default startup", mode: "demo"},
		{name: "local Engine", mode: "local", logToken: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{
				"INFRALITE_MODE":                tc.mode,
				"INFRALITE_DATA_DIR":            t.TempDir(),
				"INFRALITE_LOG_BOOTSTRAP_TOKEN": tc.logToken,
			}
			cfg, err := ConfigFrom(func(key string) string { return env[key] })
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			db, err := OpenState(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			auth, err := NewAuth(ctx, db, cfg, time.Now, logger)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(auth.bootstrapFile)
			if err != nil {
				t.Fatal(err)
			}
			token := strings.TrimSpace(string(data))
			var entry struct {
				Message string `json:"msg"`
				Token   string `json:"bootstrapToken"`
			}
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatal("expected one JSON startup log entry")
			}
			if entry.Message != "administrator setup available" {
				t.Fatal("missing setup notice")
			}
			if tc.wantToken {
				if token == "" || entry.Token != token {
					t.Fatal("startup log token differs from bootstrap file")
				}
			} else if entry.Token != "" || strings.Contains(logs.String(), token) {
				t.Fatal("unexpected token in startup logs")
			}
		})
	}
}

func TestAuthLifecycle(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Mode: "demo", Origin: "http://localhost:8080"}
	db, err := OpenState(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now()
	auth, err := NewAuth(context.Background(), db, cfg, func() time.Time { return now }, logger)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(auth.bootstrapFile)
	if err != nil {
		t.Fatal(err)
	}
	handler := Router(func(r chi.Router) {
		auth.Register(r)
		r.With(auth.Require).Get("/probe", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	}, Requests(logger), auth.Host)
	call := func(method, path, origin, body, csrf string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, cfg.Origin+"/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	credentials := `{"username":"admin","password":"correct battery staple"}`
	setup := strings.TrimSuffix(credentials, "}") + fmt.Sprintf(`,"bootstrapToken":%q}`, strings.TrimSpace(string(data)))
	if w := call("GET", "/probe", cfg.Origin, "", "", nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := call("POST", "/setup", "http://other.test", setup, "", nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { codes <- call("POST", "/setup", cfg.Origin, setup, "", nil).Code })
	}
	wg.Wait()
	first, second := <-codes, <-codes
	if first+second != 201+409 {
		t.Fatalf("setup race: %d %d", first, second)
	}
	if w := call("POST", "/setup", cfg.Origin, setup, "", nil); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if _, err := os.Stat(auth.bootstrapFile); !os.IsNotExist(err) {
		t.Fatalf("token file: %v", err)
	}

	login := func(old *http.Cookie) (*http.Cookie, string) {
		w := call("POST", "/session", cfg.Origin, credentials, "", old)
		if w.Code != 200 {
			t.Fatalf("login: %d %s", w.Code, w.Body)
		}
		c := w.Result().Cookies()[0]
		if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
			t.Fatal("unsafe session cookie")
		}
		var session struct{ CSRFToken string }
		if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil || session.CSRFToken == "" {
			t.Fatal("missing CSRF token")
		}
		return c, session.CSRFToken
	}
	old, _ := login(nil)
	cookie, csrf := login(old)
	if w := call("GET", "/probe", cfg.Origin, "", "", old); w.Code != 401 {
		t.Fatal("old cookie accepted")
	}
	if w := call("DELETE", "/session", cfg.Origin, "", "", cookie); w.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	if w := call("DELETE", "/session", "http://other.test", "", csrf, cookie); w.Code != 403 {
		t.Fatal("cross-origin logout accepted")
	}
	if w := call("DELETE", "/session", cfg.Origin, "", csrf, cookie); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w := call("GET", "/probe", cfg.Origin, "", "", cookie); w.Code != 401 {
		t.Fatal("revoked cookie accepted")
	}
	cookie, _ = login(nil)
	now = now.Add(idleTTL + time.Second)
	if w := call("GET", "/probe", cfg.Origin, "", "", cookie); w.Code != 401 {
		t.Fatal("expired cookie accepted")
	}
	cookie, _ = login(nil)
	for range 24 {
		now = now.Add(29 * time.Minute)
		if w := call("GET", "/probe", cfg.Origin, "", "", cookie); w.Code != 204 {
			t.Fatal("session expired before absolute deadline")
		}
	}
	now = now.Add(29 * time.Minute)
	if w := call("GET", "/probe", cfg.Origin, "", "", cookie); w.Code != 401 {
		t.Fatal("absolute expiry was extended")
	}
	for range 5 {
		call("POST", "/session", cfg.Origin, `{"username":"admin","password":"wrong"}`, "", nil)
	}
	if w := call("POST", "/session", cfg.Origin, credentials, "", nil); w.Code != 429 {
		t.Fatal("login was not limited")
	}
}
