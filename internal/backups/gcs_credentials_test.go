package backups

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestM26ADCRefresh(t *testing.T) {
	var refreshes atomic.Int32
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.FormValue("grant_type") != "refresh_token" ||
			r.FormValue("refresh_token") != "fixture-refresh" {
			t.Error("unexpected fixture token refresh")
		}
		w.Header().Set("Content-Type", "application/json")
		if refreshes.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "short-lived", "expires_in": 1, "token_type": "Bearer"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "refreshed", "expires_in": 3600, "token_type": "Bearer"})
	}))
	defer tokenServer.Close()
	path := filepath.Join(t.TempDir(), "adc.json")
	credentials, err := json.Marshal(map[string]string{
		"type": "authorized_user", "client_id": "fixture-client", "client_secret": "fixture-secret",
		"refresh_token": "fixture-refresh", "token_uri": tokenServer.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, credentials, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", path)
	g, err := NewGCSWithADC(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"short-lived", "refreshed", "refreshed"} {
		if token, err := g.token(); err != nil || token != want {
			t.Fatal("unexpected ADC token lifecycle", err)
		}
	}
	if refreshes.Load() != 2 {
		t.Fatal("expected a refresh followed by token reuse")
	}
}
