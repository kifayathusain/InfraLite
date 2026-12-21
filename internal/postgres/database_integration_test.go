package postgres

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestLocalPostgresDatabases(t *testing.T) {
	host, id, socket := os.Getenv("INFRALITE_TEST_PG_HOST"), os.Getenv("INFRALITE_TEST_PG_CONTAINER"), os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !privateHost(host) || !dockerID.MatchString(id) || socket == "" {
		t.Skip("requires a disposable PostgreSQL 18 fixture")
	}
	ctx, done := context.WithTimeout(t.Context(), 45*time.Second)
	defer done()
	engine, err := docker.NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	s := fixtureService(t, ctx, engine)
	admin := Endpoint{Host: host, Port: 5432, User: "postgres", Maintenance: "postgres", TLS: "disable"}
	i, err := s.add(ctx, platform.Administrator, "test", registration{Name: "lifecycle", Endpoint: admin, Password: fixturePassword, ContainerID: id})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := s.open(ctx, i, "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeConnection(conn)
	if _, err = conn.Exec(ctx, `CREATE ROLE "fixture db owner"; CREATE ROLE fixture_db_limited LOGIN PASSWORD 'limited-fixture-password'; GRANT EXECUTE ON FUNCTION pg_control_system() TO fixture_db_limited`); err != nil {
		t.Fatal(err)
	}
	execute := func(service *Service, instance Instance, action string, input databaseRequest, want string) platform.JobResult {
		t.Helper()
		payload, _ := json.Marshal(input)
		result := service.Execute(ctx, platform.Job{ID: platform.RandomToken(), Target: "postgres:" + instance.ID, Operation: "postgres.database-" + action, Payload: payload})
		if result.State != want {
			t.Fatalf("%s: %+v, want %s", action, result, want)
		}
		return result
	}
	name := `Case "Quoted"; Fixture`
	execute(s, i, "create", databaseRequest{Name: name}, "succeeded")
	execute(s, i, "create", databaseRequest{Name: name}, "failed")
	execute(s, i, "owner", databaseRequest{Name: name, Owner: "fixture db owner"}, "succeeded")
	router := chi.NewRouter()
	s.Register(router)
	preview := func(database string, want int) string {
		t.Helper()
		data, _ := json.Marshal(databaseRequest{Name: database})
		request := httptest.NewRequest(http.MethodPost, "/instances/"+i.ID+"/databases/drop-preview", strings.NewReader(string(data)))
		request.Header.Set("Content-Type", "application/json")
		got := httptest.NewRecorder()
		router.ServeHTTP(got, request)
		if got.Code != want {
			t.Fatalf("drop preview: %d %s", got.Code, got.Body)
		}
		var result struct{ Confirmation string }
		_ = json.Unmarshal(got.Body.Bytes(), &result)
		return result.Confirmation
	}
	preview("postgres", 422)
	token := preview(name, 200)
	session, err := s.open(ctx, i, name)
	if err != nil {
		t.Fatal(err)
	}
	preview(name, 409)
	execute(s, i, "drop", databaseRequest{Name: name, Confirmation: token, ConfirmName: name}, "failed")
	closeConnection(session)
	if _, err = conn.Exec(ctx, "ALTER DATABASE "+quote(name)+" OWNER TO postgres"); err != nil {
		t.Fatal(err)
	}
	preview(name, 409)
	if _, err = conn.Exec(ctx, "ALTER DATABASE "+quote(name)+` OWNER TO "fixture db owner"`); err != nil {
		t.Fatal(err)
	}
	execute(s, i, "drop", databaseRequest{Name: name, Confirmation: preview(name, 200), ConfirmName: name}, "succeeded")
	var present bool
	if err = conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", name).Scan(&present); err != nil || present {
		t.Fatalf("managed database still exists: %v", err)
	}
	if err = conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname='postgres')").Scan(&present); err != nil || !present {
		t.Fatalf("maintenance database missing: %v", err)
	}
	admin.User = "fixture_db_limited"
	limited := fixtureService(t, ctx, engine)
	li, err := limited.add(ctx, platform.Administrator, "test", registration{Name: "limited", Endpoint: admin, Password: "limited-fixture-password"})
	if err != nil {
		t.Fatal(err)
	}
	result := execute(limited, li, "create", databaseRequest{Name: "denied"}, "failed")
	if !strings.Contains(result.Message, "denied permission") {
		t.Fatal(result)
	}
}
