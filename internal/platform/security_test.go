package platform

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestSecurityEnrollmentRecoveryAndRevocation(t *testing.T) {
	ctx := context.Background()
	cfg := Config{Mode: "demo", DataDir: t.TempDir(), Origin: "http://localhost:8080"}
	db, err := OpenState(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	now := time.Now()
	a, err := NewAuth(ctx, db, cfg, func() time.Time { return now }, logger)
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(cfg.DataDir, "key")
	if err = InitKey(key); err != nil {
		t.Fatal(err)
	}
	a.SecuritySecrets(NewSecrets(key))
	handler := Router(func(r chi.Router) { a.Register(r) }, Requests(logger), a.Host)
	call := func(method, path string, body any, cookie *http.Cookie, token string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, cfg.Origin+"/api/v1"+path, bytes.NewReader(raw))
		r.Header.Set("Origin", cfg.Origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	const password = "fixture-secret-password"
	bootstrap, _ := os.ReadFile(a.bootstrapFile)
	if w := call("POST", "/setup", map[string]string{"username": "admin", "password": password, "bootstrapToken": strings.TrimSpace(string(bootstrap))}, nil, ""); w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	login := func(code string) *httptest.ResponseRecorder {
		now = now.Add(11 * time.Second)
		return call("POST", "/session", map[string]string{"username": "admin", "password": password, "code": code}, nil, "")
	}
	first := login("")
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body)
	}
	cookie := first.Result().Cookies()[0]
	token := csrf(cookie.Value)
	other := login("")
	if other.Code != 200 {
		t.Fatal(other.Code)
	}
	otherCookie := other.Result().Cookies()[0]
	if w := call("POST", "/security/totp/begin", factorInput{Password: password}, cookie, ""); w.Code != 403 {
		t.Fatal("CSRF accepted", w.Code)
	}
	now = now.Add(11 * time.Second)
	w := call("POST", "/security/totp/begin", factorInput{Password: password}, cookie, token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var enrollment struct{ Secret string }
	if err = json.Unmarshal(w.Body.Bytes(), &enrollment); err != nil {
		t.Fatal(err)
	}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(enrollment.Secret)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Second)
	w = call("POST", "/security/totp/confirm", factorInput{Password: password, Code: "xxxxxx"}, cookie, token)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body)
	}
	now = now.Add(11 * time.Second)
	code := totpCode(secret, now.Unix()/30)
	w = call("POST", "/security/totp/confirm", factorInput{Password: password, Code: code}, cookie, token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var recovery struct{ RecoveryCodes []string }
	if err = json.Unmarshal(w.Body.Bytes(), &recovery); err != nil || len(recovery.RecoveryCodes) != 8 {
		t.Fatal("codes missing", err)
	}
	if w = call("GET", "/security", nil, otherCookie, ""); w.Code != 401 {
		t.Fatal("old session survived", w.Code)
	}
	if w = login(""); w.Code != 401 {
		t.Fatal("missing factor accepted", w.Code)
	}
	if w = login(code); w.Code != 401 {
		t.Fatal("replayed factor accepted", w.Code)
	}
	if w = login(recovery.RecoveryCodes[0]); w.Code != 200 {
		t.Fatal("recovery denied", w.Code, w.Body)
	}
	newCookie := w.Result().Cookies()[0]
	if w = login(recovery.RecoveryCodes[0]); w.Code != 401 {
		t.Fatal("recovery replay accepted", w.Code)
	}
	now = now.Add(11 * time.Second)
	if w = call("POST", "/security/sessions/revoke", factorInput{Password: password}, cookie, token); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if w = call("GET", "/security", nil, newCookie, ""); w.Code != 401 {
		t.Fatal("revoked session survived", w.Code)
	}
	for _, value := range []string{password, enrollment.Secret, recovery.RecoveryCodes[0], cookie.Value} {
		if strings.Contains(logs.String(), value) {
			t.Fatal("secret appeared in logs")
		}
	}
}
func TestTOTPRFCVector(t *testing.T) {
	// RFC 6238 SHA-1 vector at t=59 has eight-digit value 94287082;
	// the corresponding six-digit OTP is 287082.
	if got := totpCode([]byte("12345678901234567890"), 1); got != "287082" {
		t.Fatal(got)
	}
}
func TestAuditBoundedRetention(t *testing.T) {
	db, err := OpenState(t.Context(), Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	if err = Audit(t.Context(), db, "administrator", "old", "target", "failed", "request", now.Add(-91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = Audit(t.Context(), db, "administrator", "desired.action", "target", "succeeded", "request", now); err != nil {
		t.Fatal(err)
	}
	items, err := SearchAudit(t.Context(), db, 0, 50, "desired", "succeeded")
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	items, err = RecentAudit(t.Context(), db, 0, 50)
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
}
