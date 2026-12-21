package docker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/moby/moby/client"
)

func TestEngineReadAndRecover(t *testing.T) {
	var online atomic.Bool
	var writes atomic.Int32
	online.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			writes.Add(1)
		}
		w.Header().Set("API-Version", "1.53")
		if !online.Load() {
			http.Error(w, "private path", 503)
			return
		}
		switch {
		case r.URL.Path == "/_ping":
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprintf(w, `[{"Id":%q,"Names":["/echo"],"Image":"example/echo:1","State":"running","Status":"Up (healthy)","Labels":{"com.docker.compose.project":"demo","private":"SECRET"}}]`, demoContainer)
		case strings.HasSuffix(r.URL.Path, "/containers/"+demoContainer+"/json"):
			fmt.Fprintf(w, `{"Id":%q,"Name":"/echo","State":{"Status":"running","Health":{"Status":"healthy","Log":[{"Output":"SECRET"}]}},"Config":{"Image":"example/echo:1","Env":["SECRET=value"],"Labels":{"io.infralite.self":"true"}},"HostConfig":{"RestartPolicy":{"Name":"always"}},"Mounts":[{"Type":"bind","Source":"/SECRET","Destination":"/app"}]}`, demoContainer)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cli, err := client.New(client.WithHost(server.URL), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	engine := &Engine{client: cli}
	items, err := engine.Containers(context.Background())
	if err != nil || len(items) != 1 || items[0].Health != "healthy" || items[0].ComposeProject != "demo" {
		t.Fatalf("discovery: %+v %v", items, err)
	}
	detail, err := engine.Container(context.Background(), demoContainer)
	if err != nil || detail.Ownership != "self" || detail.RestartPolicy != "always" || strings.Contains(fmt.Sprintf("%+v", detail), "SECRET") {
		t.Fatalf("inspect: %+v %v", detail, err)
	}
	online.Store(false)
	if _, err := engine.Containers(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("disconnect: %v", err)
	}
	online.Store(true)
	if _, err := engine.Containers(context.Background()); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	if writes.Load() != 0 {
		t.Fatal("inventory called a write method")
	}
}

func TestDemoInventoryRoutes(t *testing.T) {
	r := platformRouter(NewService(NewDemo(), "demo"))
	for _, tc := range []struct {
		path  string
		code  int
		match string
	}{
		{"/containers?limit=1", 200, `"nextCursor":"` + demoContainer + `"`},
		{"/containers/" + demoContainer, 200, `"restartPolicy":"no"`},
		{"/containers/demo-echo", 404, `"code":"resource_not_found"`},
		{"/containers?limit=201", 422, `"code":"invalid_limit"`},
		{"/volumes", 200, `"name":"demo-data"`},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1"+tc.path, nil))
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.match) {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body)
		}
	}
}
