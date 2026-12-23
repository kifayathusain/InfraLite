package docker

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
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

func TestSnapshot(t *testing.T) {
	p := t.TempDir() + "/metrics"
	now := time.Now()
	if snapshotAt(p, now).Errors["collector"] == "" {
		t.Fatal("missing")
	}
	b, _ := json.Marshal(HostMetrics{Sample: now, Swap: &Capacity{}})
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if m := snapshotAt(p, now); m.Swap == nil || m.CPUPercent != nil {
		t.Fatal(m)
	}
	if m := snapshotAt(p, now.Add(time.Minute)); m.Swap != nil || m.Errors["collector"] != "stale" {
		t.Fatal(m)
	}
}

func TestHistoryBound(t *testing.T) {
	var s sampler
	for i := 0; i < 70; i++ {
		s.add(HostMetrics{Sample: time.Unix(int64(i), 0)})
	}
	if len(s.history) != 60 || s.history[0].Sample.Unix() != 10 {
		t.Fatal("history eviction")
	}
}

func TestSustained(t *testing.T) {
	var history []HostMetrics
	for i, v := range []float64{91, 92, 93, -1, 90, 70} {
		history = append(history, HostMetrics{Sample: time.Unix(int64(i*10), 0), CPUPercent: &v})
		active, known := sustained(history, func(m HostMetrics) float64 { return *m.CPUPercent })
		if active != (i == 2) || known != (i == 2 || i == 5) {
			t.Fatal(i, active, known)
		}
	}
}
