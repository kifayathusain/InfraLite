package postgres

import (
	"context"
	"encoding/json"
	"errors"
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

func TestLocalPostgresRoles(t *testing.T) {
	host, id, socket := os.Getenv("INFRALITE_TEST_PG_HOST"), os.Getenv("INFRALITE_TEST_PG_CONTAINER"), os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !privateHost(host) || !dockerID.MatchString(id) || socket == "" {
		t.Skip("requires a disposable PostgreSQL 18 fixture")
	}
	ctx, done := context.WithTimeout(t.Context(), 70*time.Second)
	defer done()
	engine, err := docker.NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	s := fixtureService(t, ctx, engine)
	admin := Endpoint{Host: host, Port: 5432, User: "postgres", Maintenance: "postgres", TLS: "disable"}
	i, err := s.add(ctx, platform.Administrator, "test", registration{Name: "roles", Endpoint: admin, Password: fixturePassword, ContainerID: id})
	if err != nil {
		t.Fatal(err)
	}
	execute := func(operation string, input any, want string) {
		t.Helper()
		payload, _ := json.Marshal(input)
		item := platform.Job{Target: "postgres:" + i.ID, Operation: "postgres." + operation, ID: platform.RandomToken(), Payload: payload}
		if result := s.Execute(ctx, item); result.State != want {
			t.Fatalf("%s %+v: %+v, want %s", operation, input, result, want)
		}
	}
	const dbname = "role_permissions"
	const owner = "fixture_role_owner"
	const migrator = "fixture_role_migrate"
	const app = "fixture_role_app"
	const reader = "fixture_role_reader"
	const backup = "fixture_role_backup"
	const group = "fixture_role_group"
	const unused = "fixture_role_unused"
	execute("database-create", databaseRequest{Name: dbname}, "succeeded")
	for _, name := range []string{owner, migrator, app, reader, backup, group, unused} {
		execute("role", roleRequest{Action: "create", Name: name, Login: name != group && name != unused}, "succeeded")
	}
	grant := func(name, preset string, creators ...string) {
		t.Helper()
		execute("grant", grantRequest{Role: name, Database: dbname, Schema: "public", Preset: preset, Creators: creators}, "succeeded")
	}
	grant(owner, "owner")
	grant(migrator, "migration")
	secret := func(name string) string {
		t.Helper()
		var id string
		if err = s.db.QueryRowContext(ctx, "SELECT secret_id FROM postgres_roles WHERE name=? AND instance_id=?", name, i.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		raw, err := s.secrets.Open(ctx, s.db, id, rolePurpose(i, name))
		if err != nil {
			t.Fatal(err)
		}
		defer clear(raw)
		return string(raw)
	}
	connect := func(name string) *pgx.Conn {
		t.Helper()
		endpoint := admin
		endpoint.User = name
		conn, err := endpoint.connect(ctx, secret(name), dbname)
		if err != nil {
			t.Fatalf("connect %s: %v", name, err)
		}
		t.Cleanup(func() { closeConnection(conn) })
		return conn
	}
	ownerConn := connect(owner)
	sqlOK := func(conn *pgx.Conn, statement string) {
		t.Helper()
		if _, err = conn.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	denied := func(conn *pgx.Conn, statement string) {
		t.Helper()
		if _, err = conn.Exec(ctx, statement); !errors.Is(providerError(err), errDenied) {
			t.Fatalf("expected permission denial: %s: %v", statement, err)
		}
	}
	sqlOK(ownerConn, "CREATE TABLE public.before_grants(id bigint GENERATED ALWAYS AS IDENTITY,payload text); CREATE SEQUENCE public.before_seq")
	grant(app, "app", migrator)
	grant(reader, "read-only", migrator)
	grant(backup, "backup", migrator)
	grant(group, "read-only", migrator)
	execute("role", roleRequest{Action: "add-member", Name: group, Member: reader}, "succeeded")
	sqlOK(ownerConn, "CREATE TABLE public.after_owner(id bigint GENERATED ALWAYS AS IDENTITY,payload text); CREATE SEQUENCE public.after_seq")
	sqlOK(connect(migrator), "CREATE TABLE public.after_migration(id bigint GENERATED ALWAYS AS IDENTITY,payload text)")
	appConn := connect(app)
	readConn := connect(reader)
	for _, table := range []string{"before_grants", "after_owner", "after_migration"} {
		sqlOK(appConn, "INSERT INTO public."+quote(table)+"(payload) VALUES('ready')")
		sqlOK(readConn, "SELECT * FROM public."+quote(table))
		denied(readConn, "INSERT INTO public."+quote(table)+"(payload) VALUES('denied')")
	}
	sqlOK(appConn, "SELECT nextval('public.before_seq'),nextval('public.after_seq')")
	sqlOK(readConn, "SELECT last_value FROM public.after_seq")
	denied(readConn, "SELECT nextval('public.after_seq')")
	denied(appConn, "CREATE ROLE must_not_have_admin_rights")
	denied(appConn, "CREATE TABLE public.app_must_not_create(value int)")
	sqlOK(connect(backup), "SELECT * FROM public.after_migration")
	old := secret(app)
	execute("role", roleRequest{Action: "rotate", Name: app}, "succeeded")
	endpoint := admin
	endpoint.User = app
	if conn, err := endpoint.connect(ctx, old, dbname); !errors.Is(err, errDenied) {
		if conn != nil {
			closeConnection(conn)
		}
		t.Fatalf("old password still works: %v", err)
	}
	newConn := connect(app)
	execute("role", roleRequest{Action: "login", Name: app, Login: false}, "succeeded")
	if conn, err := endpoint.connect(ctx, secret(app), dbname); !errors.Is(err, errDenied) {
		if conn != nil {
			closeConnection(conn)
		}
		t.Fatalf("disabled login still works: %v", err)
	}
	execute("role", roleRequest{Action: "login", Name: app, Login: true}, "succeeded")
	execute("grant", grantRequest{Role: app, Database: dbname, Schema: "public", Preset: "app", Revoke: true}, "succeeded")
	denied(newConn, "INSERT INTO public.after_owner(payload) VALUES('revoked')")
	sqlOK(ownerConn, "CREATE TABLE public.after_revoke(value int)")
	denied(newConn, "SELECT * FROM public.after_revoke")
	router := chi.NewRouter()
	s.Register(router)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/instances/"+i.ID+"/access?database="+dbname+"&schema=public&role="+reader, nil))
	var a accessView
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &a) != nil || !a.RoleSchemaUsage || len(a.PublicDatabase) == 0 || len(a.ConnectDatabases) < 2 || len(a.Inherited) == 0 {
		t.Fatalf("effective access: %d %s", res.Code, res.Body)
	}
	preview := func(name string) string {
		t.Helper()
		payload, _ := json.Marshal(roleRequest{Name: name})
		req := httptest.NewRequest(http.MethodPost, "/instances/"+i.ID+"/roles/drop-preview", strings.NewReader(string(payload)))
		req.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		var body struct{ Confirmation string }
		if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &body) != nil {
			t.Fatalf("role drop preview: %d %s", result.Code, result.Body)
		}
		return body.Confirmation
	}
	if token := preview(owner); token != "" {
		t.Fatal("owner with dependencies became droppable")
	}
	if token := preview(group); token != "" {
		t.Fatal("group with members became droppable")
	}
	execute("role", roleRequest{Action: "drop", Name: unused, ConfirmName: unused, Confirmation: preview(unused)}, "succeeded")
}
