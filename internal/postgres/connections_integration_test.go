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
	"github.com/jackc/pgx/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type testReauth struct{}

func (testReauth) Reauthenticate(w http.ResponseWriter, _ *http.Request, password string) bool {
	if password == "authorized" {
		return true
	}
	w.WriteHeader(http.StatusForbidden)
	return false
}

func TestLocalPostgresConnections(t *testing.T) {
	host, id, socket := os.Getenv("INFRALITE_TEST_PG_HOST"), os.Getenv("INFRALITE_TEST_PG_CONTAINER"), os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !privateHost(host) || !dockerID.MatchString(id) || socket == "" {
		t.Skip("requires a disposable PostgreSQL 18 fixture")
	}
	ctx, done := context.WithTimeout(t.Context(), 35*time.Second)
	defer done()
	engine, err := docker.NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	s := fixtureService(t, ctx, engine)
	if err = s.ConnectionSettings(testReauth{}, "http://localhost:5050/pgadmin"); err != nil {
		t.Fatal(err)
	}
	admin := Endpoint{Host: host, Port: 5432, User: "postgres", Maintenance: "postgres", TLS: "disable"}
	i, err := s.add(ctx, platform.Administrator, "test", registration{Name: "clients", Endpoint: admin, Password: fixturePassword, ContainerID: id})
	if err != nil {
		t.Fatal(err)
	}
	maintenance, err := s.open(ctx, i, "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeConnection(maintenance)
	const role = `fixture login @ "quoted"`
	const database = "fixture conn/@ space"
	const password = `Sëcret'"#/;@ ?`
	verifier, err := postgresVerifier(password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = maintenance.Exec(ctx, "CREATE ROLE "+quote(role)+" LOGIN PASSWORD '"+verifier+"'"); err != nil {
		t.Fatal(err)
	}
	if _, err = maintenance.Exec(ctx, "CREATE ROLE fixture_existing_login LOGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err = maintenance.Exec(ctx, "CREATE DATABASE "+quote(database)); err != nil {
		t.Fatal(err)
	}
	var oid uint32
	if err = maintenance.QueryRow(ctx, "SELECT oid FROM pg_roles WHERE rolname=$1", role).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	sealed, err := s.secrets.Seal(rolePurpose(i, role), []byte(password))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = sealed.Insert(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO postgres_roles(instance_id,name,oid,secret_id) VALUES(?,?,?,?)", i.ID, role, oid, sealed.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	s.Register(router)
	run := func(in connectionRequest, status int) connectionDetails {
		t.Helper()
		data, _ := json.Marshal(in)
		req := httptest.NewRequest(http.MethodPost, "/instances/"+i.ID+"/connections", strings.NewReader(string(data)))
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != status || out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("connection detail response: %d", out.Code)
		}
		var reply connectionDetails
		if status == 200 && json.Unmarshal(out.Body.Bytes(), &reply) != nil {
			t.Fatal("malformed connection response")
		}
		return reply
	}
	in := connectionRequest{Role: role, Database: database, Endpoint: "registered"}
	result := run(in, 200)
	if result.CredentialStatus != "hidden" || strings.Contains(result.Formats["uri"], "S%C3%ABcret") {
		t.Fatal("masked formats include a password")
	}
	in.Reveal = true
	in.AdminPassword = "incorrect"
	run(in, 403)
	in.AdminPassword = "authorized"
	result = run(in, 200)
	if result.CredentialStatus != "revealed" || result.PgAdmin != "http://localhost:5050/pgadmin" {
		t.Fatal("missing reveal or safe shortcut")
	}
	conn, err := pgx.Connect(ctx, result.Formats["uri"])
	if err != nil {
		t.Fatal("generated PostgreSQL URI could not authenticate")
	}
	defer closeConnection(conn)
	var actualRole, actualDB string
	if err = conn.QueryRow(ctx, "SELECT current_user,current_database()").Scan(&actualRole, &actualDB); err != nil || actualRole != role || actualDB != database {
		t.Fatal("URI reached the wrong role or database")
	}
	unknown := run(connectionRequest{Role: "fixture_existing_login", Database: database, Endpoint: "registered"}, 200)
	if unknown.CredentialStatus != "unknown" || strings.Contains(unknown.Formats["node"], "password") {
		t.Fatal("unexpected password for a discovered role")
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM audit_logs WHERE action='postgres.reveal'").Scan(&count); err != nil || count != 1 {
		t.Fatal("reveal audit missing or duplicated")
	}
}
