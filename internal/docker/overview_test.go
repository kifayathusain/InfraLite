package docker

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestOverviewHandlesUnavailableAndEmptySources(t *testing.T) {
	db, err := platform.OpenState(context.Background(), platform.Config{Mode: "local", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		engine   Inventory
		expected string
	}{
		{Unavailable{}, `"containers":null`},
		{&Demo{containers: map[string]Container{}}, `"running":0`},
	} {
		router := platform.Router(func(r chi.Router) { NewService(tc.engine, "local").RegisterOverview(r, db, nil, time.Now()) })
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, httptest.NewRequest("GET", "/api/v1/overview", nil))
		for _, match := range []string{tc.expected, `"ram":null`, `"activity":[]`} {
			if resp.Code != 200 || !strings.Contains(resp.Body.String(), match) {
				t.Fatalf("%d %s, expected %q", resp.Code, resp.Body, match)
			}
		}
	}
}
