package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

const fixturePassword = "disposable-postgres-fixture"

func fixtureService(t *testing.T, ctx context.Context, engine *docker.Engine) *Service {
	t.Helper()
	dir := t.TempDir()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "local", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key := filepath.Join(dir, "fixture.key")
	if err = platform.InitKey(key); err != nil {
		t.Fatal(err)
	}
	return New(db, platform.NewSecrets(key), engine, platform.NewJobs(db, nil, func(err error) { t.Error(err) }))
}

func TestLocalPostgresRegistration(t *testing.T) {
	host, id, socket := os.Getenv("INFRALITE_TEST_PG_HOST"), os.Getenv("INFRALITE_TEST_PG_CONTAINER"), os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !privateHost(host) || !dockerID.MatchString(id) || socket == "" {
		t.Skip("requires a private PostgreSQL 18 fixture on the isolated Docker daemon")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	engine, err := docker.NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	s := fixtureService(t, ctx, engine)
	admin := Endpoint{Host: host, Port: 5432, User: "postgres", Maintenance: "postgres", TLS: "disable"}
	physical, err := admin.connect(ctx, fixturePassword, "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeConnection(physical)
	var before, after int
	if err = physical.QueryRow(ctx, "SELECT count(*) FROM pg_roles").Scan(&before); err != nil {
		t.Fatal(err)
	}
	items, err := s.discover(ctx)
	if err != nil || len(items) != 1 || items[0].ID != id {
		t.Fatalf("candidate discovery: %+v %v", items, err)
	}
	if err = physical.QueryRow(ctx, "SELECT count(*) FROM pg_roles").Scan(&after); err != nil || after != before {
		t.Fatalf("discovery changed roles: %d to %d %v", before, after, err)
	}
	if _, err = s.add(ctx, platform.Administrator, "test", registration{Name: "invalid", Endpoint: admin, Password: "incorrect", ContainerID: id}); !errors.Is(err, errDenied) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err = physical.Exec(ctx, "CREATE ROLE fixture_limited LOGIN PASSWORD 'limited-fixture-password'"); err != nil {
		t.Fatal(err)
	}
	admin.User = "fixture_limited"
	instance, err := s.add(ctx, platform.Administrator, "test", registration{Name: "limited", Endpoint: admin, Password: "limited-fixture-password", ContainerID: id})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	s.Register(router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/instances/"+instance.ID, nil))
	var detail struct{ Capabilities Capabilities }
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &detail) != nil || detail.Capabilities.CreateDatabase || detail.Capabilities.CreateRole || len(detail.Capabilities.Reasons) < 2 {
		t.Fatalf("limited capabilities: %d %s", response.Code, response.Body)
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/instances/"+instance.ID+"/logs", nil))
	if response.Code != 200 {
		t.Fatalf("bounded logs: %d", response.Code)
	}
	var secrets, instances int
	if err = s.db.QueryRow("SELECT (SELECT count(*) FROM secrets),(SELECT count(*) FROM postgres_instances)").Scan(&secrets, &instances); err != nil || secrets != 1 || instances != 1 {
		t.Fatalf("wrong credentials persisted: %d %d %v", secrets, instances, err)
	}
}
