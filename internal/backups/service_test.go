package backups

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/postgres"
)

type fakeSource struct {
	fail    bool
	creates int
	major   int
}

func (f *fakeSource) BackupConnection(context.Context, string, string) (postgres.BackupSource, error) {
	if f.fail {
		return postgres.BackupSource{}, errors.New("denied")
	}
	return postgres.BackupSource{Version: "18.1", Major: 18, Size: 4096}, nil
}
func (f *fakeSource) RestoreMaintenance(context.Context, string) (postgres.BackupSource, error) {
	return postgres.BackupSource{Major: f.major}, nil
}
func (f *fakeSource) CreateRestoreDatabase(context.Context, string, string) (postgres.BackupSource, error) {
	f.creates++
	return postgres.BackupSource{Major: f.major}, nil
}

type fakeTools struct {
	fail, invalid, restoreFail bool
	restores                   int
}

func (f *fakeTools) Version(context.Context) (string, int, error) {
	return "pg_dump (PostgreSQL) 18.1", 18, nil
}
func (f *fakeTools) Dump(_ context.Context, _ postgres.BackupSource, w io.Writer) error {
	_, err := io.WriteString(w, "PGDMP fixture data")
	if f.fail {
		return errors.New("tool failed")
	}
	return err
}
func (f *fakeTools) List(_ context.Context, path string) error {
	b, err := os.ReadFile(path)
	if err != nil || f.invalid || string(b) != "PGDMP fixture data" {
		return errors.New("invalid archive")
	}
	return nil
}
func (f *fakeTools) Restore(_ context.Context, _ postgres.BackupSource, _ string) error {
	f.restores++
	if f.restoreFail {
		return errors.New("restore failed")
	}
	return nil
}
func fixture(t *testing.T) (*Service, *fakeSource, *fakeTools, string) {
	t.Helper()
	root := t.TempDir()
	db, err := platform.OpenState(t.Context(), platform.Config{DataDir: root, Mode: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	id := platform.RandomToken()
	// Registered instance fixture; the fake never opens this secret.
	if _, err = db.ExecContext(t.Context(), "INSERT INTO secrets(id,purpose,key_version,nonce,ciphertext) VALUES('test','test',1,x'00',x'00')"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), "INSERT INTO postgres_instances(id,name,host,port,maintenance,username,tls,secret_id,created_at) VALUES(?, 'fixture','127.0.0.1',5432,'postgres','fixture','disable','test',0)", id); err != nil {
		t.Fatal(err)
	}
	source := &fakeSource{major: 18}
	tools := &fakeTools{}
	jobs := platform.NewJobs(db, nil, func(error) {})
	return New(db, jobs, source, tools, filepath.Join(root, "archives")), source, tools, id
}
func TestM24BackupPublication(t *testing.T) {
	s, source, tools, id := fixture(t)
	ctx := t.Context()
	in := Request{InstanceID: id, Database: "app"}
	b, err := s.backup(ctx, platform.RandomToken(), in)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("PGDMP fixture data"))
	if b.Checksum != hex.EncodeToString(want[:]) || b.Verification != "archive_checked" || b.Bytes != int64(len("PGDMP fixture data")) {
		t.Fatalf("unexpected metadata: %+v", b)
	}
	f, err := s.verifiedFile(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	for _, test := range []struct {
		name string
		set  func()
	}{
		{"tool failure", func() { tools.fail = true }}, {"invalid listing", func() { tools.fail = false; tools.invalid = true }}, {"permission", func() { tools.invalid = false; source.fail = true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.set()
			bad := platform.RandomToken()
			if _, err := s.backup(ctx, bad, in); err == nil {
				t.Fatal("published failure")
			}
			if _, err := os.Stat(s.path(bad)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("partial published")
			}
		})
	}
	if err = os.WriteFile(s.path(b.ID), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if f, err = s.verifiedFile(ctx, b); err == nil {
		f.Close()
		t.Fatal("corrupt archive accepted")
	}
}

func TestM24BackupRoutes(t *testing.T) {
	s, _, _, id := fixture(t)
	cfg := platform.Config{DataDir: t.TempDir(), Mode: "demo", Origin: "http://127.0.0.1:8080"}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	auth, err := platform.NewAuth(t.Context(), s.db, cfg, time.Now, logger)
	if err != nil {
		t.Fatal(err)
	}
	handler := platform.Router(func(r chi.Router) {
		auth.Register(r)
		r.Group(func(r chi.Router) {
			r.Use(auth.Require)
			s.Register(r)
		})
	}, platform.Requests(logger), auth.Host)
	var cookie *http.Cookie
	call := func(method, path, body, csrf string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, cfg.Origin+"/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Origin", cfg.Origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, status)
		}
		return w
	}
	b, err := s.backup(t.Context(), platform.RandomToken(), Request{InstanceID: id, Database: "app"})
	if err != nil {
		t.Fatal(err)
	}
	download := "/backups/" + b.ID + "/download"
	call(http.MethodGet, download, "", "", http.StatusUnauthorized)
	token, err := os.ReadFile(filepath.Join(cfg.DataDir, "bootstrap-token"))
	if err != nil {
		t.Fatal(err)
	}
	const credentials = `{"username":"admin","password":"backup fixture password"}`
	setup := strings.TrimSuffix(credentials, "}") + `,"bootstrapToken":` + strconv.Quote(strings.TrimSpace(string(token))) + "}"
	call(http.MethodPost, "/setup", setup, "", http.StatusCreated)
	login := call(http.MethodPost, "/session", credentials, "", http.StatusOK)
	cookies := login.Result().Cookies()
	var session struct{ CSRFToken string }
	if err := json.Unmarshal(login.Body.Bytes(), &session); err != nil || len(cookies) != 1 || session.CSRFToken == "" {
		t.Fatal("missing session cookie or CSRF token")
	}
	cookie = cookies[0]
	create := `{"instanceId":` + strconv.Quote(id) + `,"database":"app"}`
	call(http.MethodPost, "/backups", create, "", http.StatusForbidden)
	call(http.MethodPost, "/backups", `{"instanceId":"invalid","database":"app"}`, session.CSRFToken, http.StatusUnprocessableEntity)
	call(http.MethodPost, "/backups", create, session.CSRFToken, http.StatusAccepted)
	schedule := `{"instanceId":` + strconv.Quote(id) + `,"database":"app","zone":"Asia/Kolkata","hour":2,"minute":0,"localDays":7,"cloudDays":30,"enabled":true}`
	call(http.MethodPost, "/schedules", schedule, "", http.StatusForbidden)
	call(http.MethodPost, "/schedules", strings.Replace(schedule, "Asia/Kolkata", "Local", 1), session.CSRFToken, http.StatusUnprocessableEntity)
	call(http.MethodPost, "/schedules", schedule, session.CSRFToken, http.StatusCreated)
	const destinationJSON = `{"bucket":"fixture-bucket","prefix":"backups/"}`
	call(http.MethodPost, "/destinations", destinationJSON, "", http.StatusForbidden)
	call(http.MethodPost, "/destinations", `{"bucket":"127.0.0.1","prefix":"backups"}`, session.CSRFToken, http.StatusUnprocessableEntity)
	created := call(http.MethodPost, "/destinations", destinationJSON, session.CSRFToken, http.StatusCreated)
	var destination Destination
	if err := json.Unmarshal(created.Body.Bytes(), &destination); err != nil || destination.Prefix != "backups" {
		t.Fatal("invalid destination response", err)
	}
	call(http.MethodPost, "/destinations", `{"bucket":"fixture-bucket","prefix":"backups"}`, session.CSRFToken, http.StatusConflict)
	gcs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get("prefix") != "backups/infralite/" {
			t.Error("connection check did not stay within the registered prefix")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer gcs.Close()
	s.Cloud(newGCS(func() (string, error) { return "fixture", nil }))
	s.cloud.base = gcs.URL
	call(http.MethodPost, "/destinations/"+destination.ID+"/test", "{}", session.CSRFToken, http.StatusOK)
	call(http.MethodPost, "/backups/"+b.ID+"/upload", `{"destinationId":`+strconv.Quote(destination.ID)+`}`, session.CSRFToken, http.StatusAccepted)
	call(http.MethodPost, "/backups/"+b.ID+"/cloud-delete", `{"confirmId":`+strconv.Quote(b.ID)+`,"generation":"41"}`, session.CSRFToken, http.StatusConflict)
	schedules := call(http.MethodGet, "/schedules", "", "", http.StatusOK)
	if !strings.Contains(schedules.Body.String(), "Asia/Kolkata") {
		t.Fatal("schedule missing from history")
	}
	history := call(http.MethodGet, "/backups", "", "", http.StatusOK)
	if !strings.Contains(history.Body.String(), b.Checksum) {
		t.Fatal("backup metadata missing from history")
	}
	file := call(http.MethodGet, download, "", "", http.StatusOK)
	if file.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(file.Header().Get("Content-Disposition"), "attachment; ") ||
		file.Body.String() != "PGDMP fixture data" {
		t.Fatal("unexpected archive download")
	}
	if err := os.Truncate(s.path(b.ID), 1); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, download, "", "", http.StatusConflict)
}

func TestM25DailyAndCatchup(t *testing.T) {
	now := time.Date(2026, 3, 7, 10, 0, 0, 0, time.UTC)
	next, err := nextDaily(now, "Asia/Kolkata", 2, 0)
	if err != nil || !next.Equal(time.Date(2026, 3, 7, 20, 30, 0, 0, time.UTC)) {
		t.Fatal(next, err)
	}
	next, err = nextDaily(now, "America/New_York", 2, 30)
	if err != nil || !next.Equal(time.Date(2026, 3, 9, 6, 30, 0, 0, time.UTC)) {
		t.Fatal("spring gap", next, err)
	}
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	next, err = nextDaily(first, "America/New_York", 1, 30)
	if err != nil || !next.Equal(time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC)) {
		t.Fatal("fall duplicate", next, err)
	}
	s, _, _, id := fixture(t)
	schedule := platform.RandomToken()
	ctx := t.Context()
	if _, err = s.db.ExecContext(ctx, "INSERT INTO schedules(id,instance_id,database_name,actor,zone,hour,minute,local_days,cloud_days,next_run,enabled) VALUES(?,?,?,?,?,?,?,?,?,?,?)", schedule, id, "app", "operator", "Asia/Kolkata", 2, 0, 7, 30, now.Add(-72*time.Hour).Unix(), true); err != nil {
		t.Fatal(err)
	}
	if err = s.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err = s.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM jobs").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestM25CleanupOccurrence(t *testing.T) {
	s, _, _, _ := fixture(t)
	ctx := t.Context()
	id := "sha256:" + strings.Repeat("a", 64)
	s.ScheduleImageCleanup(id)
	now := time.Date(2026, 4, 1, 14, 0, 0, 0, time.UTC)
	if err := s.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM jobs").Scan(&count); err != nil || count != 0 {
		t.Fatal("cleanup should first wait for its daily window", count, err)
	}
	for range 2 {
		if err := s.Tick(ctx, now.AddDate(0, 0, 4)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE operation='cleanup.scheduled-image' AND target=?", "images:"+id).Scan(&count); err != nil || count != 1 {
		t.Fatal("expected exactly one cleanup catch-up for the configured image", count, err)
	}
}
func TestM26GCSFixture(t *testing.T) {
	payload := []byte("archive fixture")
	h := crc32.New(crc32.MakeTable(crc32.Castagnoli))
	h.Write(payload)
	crc := base64.StdEncoding.EncodeToString(h.Sum(nil))
	for _, mode := range []string{"success", "denied", "mismatch", "retry"} {
		t.Run(mode, func(t *testing.T) {
			var server *httptest.Server
			puts := 0
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("missing scoped token")
				}
				if mode == "denied" {
					w.WriteHeader(403)
					return
				}
				if r.Method == "POST" {
					if r.URL.Query().Get("ifGenerationMatch") != "0" {
						t.Error("missing precondition")
					}
					w.Header().Set("Location", server.URL+"/session")
					return
				}
				puts++
				if mode == "retry" && puts == 1 {
					w.WriteHeader(503)
					return
				}
				if strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */") {
					w.WriteHeader(308)
					return
				}
				got, _ := io.ReadAll(r.Body)
				if string(got) != string(payload) {
					t.Errorf("bad upload: %q", got)
				}
				c := crc
				if mode == "mismatch" {
					c = "bad"
				}
				json.NewEncoder(w).Encode(objectMetadata{Generation: "123", CRC: c, Size: strconv.Itoa(len(payload))})
			}))
			defer server.Close()
			g := GCS{base: server.URL, client: server.Client(), token: func() (string, error) { return "fixture", nil }}
			_, err := g.upload(t.Context(), Destination{Bucket: "fixture-bucket"}, "infralite/fixture.dump", platform.RandomToken(), bytes.NewReader(payload), int64(len(payload)))
			if (err == nil) != (mode == "success" || mode == "retry") {
				t.Fatalf("%s: %v", mode, err)
			}
		})
	}
}
func TestM27RestoreOnlyFresh(t *testing.T) {
	s, source, tools, id := fixture(t)
	ctx := t.Context()
	b, err := s.backup(ctx, platform.RandomToken(), Request{InstanceID: id, Database: "app"})
	if err != nil {
		t.Fatal(err)
	}
	in := RestoreRequest{BackupID: b.ID, InstanceID: id, Database: "restored", ConfirmName: "restored"}
	source.major = 17
	if err = s.restore(ctx, in); err == nil || source.creates != 0 {
		t.Fatal("incompatible target modified")
	}
	source.major = 18
	tools.restoreFail = true
	if err = s.restore(ctx, in); err == nil || tools.restores != 1 {
		t.Fatal("restore failure not detected")
	}
	tools.restoreFail = false
	if err = s.restore(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := s.get(ctx, b.ID)
	if err != nil || got.Verification != "restore_completed" {
		t.Fatal(got, err)
	}
}
func TestM28SetStaging(t *testing.T) {
	s, _, _, id := fixture(t)
	ctx := t.Context()
	root := t.TempDir()
	s.SetRoot(root)
	if err := os.WriteFile(filepath.Join(root, "marker"), []byte("marker"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := s.backup(ctx, platform.RandomToken(), Request{InstanceID: id, Database: "app"})
	if err != nil {
		t.Fatal(err)
	}
	set := platform.RandomToken()
	if err = s.createSet(ctx, set, SetRequest{BackupID: b.ID, Files: []string{"marker"}, IncludeState: true}); err != nil {
		t.Fatal(err)
	}
	job := platform.RandomToken()
	if err = s.stageSet(ctx, set, job); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(s.dir, "staged-"+job, "files", "marker"))
	if err != nil || string(got) != "marker" {
		t.Fatal(string(got), err)
	}
	if err = s.createSet(ctx, platform.RandomToken(), SetRequest{BackupID: b.ID, Files: []string{"../marker"}}); err == nil {
		t.Fatal("traversal accepted")
	}
	if err = os.Remove(filepath.Join(s.dir, "set-"+set, "files", "marker")); err != nil {
		t.Fatal(err)
	}
	if err = s.stageSet(ctx, set, platform.RandomToken()); err == nil {
		t.Fatal("incomplete set accepted")
	}
}

func TestM26GenerationPrecondition(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Query().Get("ifGenerationMatch") != "42" || r.URL.Query().Get("generation") != "42" {
			t.Error("missing exact generation")
		}
		w.WriteHeader(http.StatusPreconditionFailed)
	}))
	defer server.Close()
	g := GCS{base: server.URL, client: server.Client(), token: func() (string, error) { return "fixture", nil }}
	if err := g.remove(t.Context(), Destination{Bucket: "fixture-bucket"}, "infralite/test.dump", "42"); err == nil {
		t.Fatal("stale generation accepted")
	}
}

func (f *fakeTools) GlobalsVersion(context.Context) (string, int, error) {
	return "pg_dumpall (PostgreSQL) 18.1", 18, nil
}

func (f *fakeTools) Globals(_ context.Context, _ postgres.BackupSource, w io.Writer) error {
	if f.invalid {
		_, err := io.WriteString(w, "invalid export")
		return err
	}
	_, err := io.WriteString(w, "-- PostgreSQL database cluster dump\nCREATE ROLE fixture;")
	return err
}

func TestM24EncryptedAndGlobals(t *testing.T) {
	s, _, tools, id := fixture(t)
	key := filepath.Join(t.TempDir(), "key")
	if err := platform.InitKey(key); err != nil {
		t.Fatal(err)
	}
	s.Secrets(platform.NewSecrets(key))
	b, err := s.backup(t.Context(), platform.RandomToken(), Request{InstanceID: id, Database: "app", Encrypt: true})
	if err != nil || b.Format != encryptedFormat {
		t.Fatal(b, err)
	}
	data, err := os.ReadFile(s.path(b.ID))
	if err != nil || strings.Contains(string(data), "PGDMP") {
		t.Fatal("plaintext published", err)
	}
	f, err := s.verifiedFile(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	other := filepath.Join(t.TempDir(), "other")
	if err = platform.InitKey(other); err != nil {
		t.Fatal(err)
	}
	s.Secrets(platform.NewSecrets(other))
	if f, err = s.verifiedFile(t.Context(), b); err == nil {
		f.Close()
		t.Fatal("wrong key accepted")
	}
	s.Secrets(platform.NewSecrets(key))
	g, err := s.backup(t.Context(), platform.RandomToken(), Request{InstanceID: id, Globals: true})
	if err != nil || g.Format != globalsFormat || g.ToolVersion != "pg_dumpall (PostgreSQL) 18.1" {
		t.Fatal(g, err)
	}
	f, err = s.verifiedFile(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	tools.invalid = true
	if _, err = s.backup(t.Context(), platform.RandomToken(), Request{InstanceID: id, Globals: true}); err == nil {
		t.Fatal("invalid globals published")
	}
	matches, _ := filepath.Glob(filepath.Join(s.dir, "*.partial"))
	if len(matches) != 0 {
		t.Fatal("temporary file leaked", matches)
	}
}

func TestM27CloudRestore(t *testing.T) {
	s, source, _, id := fixture(t)
	b, err := s.backup(t.Context(), platform.RandomToken(), Request{InstanceID: id, Database: "app"})
	if err != nil {
		t.Fatal(err)
	}
	dest := platform.RandomToken()
	if _, err = s.db.ExecContext(t.Context(), "INSERT INTO destinations VALUES(?,?,?)", dest, "fixture-bucket", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(t.Context(), "UPDATE backup_sets SET remote_generation='42',remote_destination=? WHERE id=?", dest, b.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(s.path(b.ID)); err != nil {
		t.Fatal(err)
	}
	mode := "bad"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("generation") != "42" || r.URL.Query().Get("ifGenerationMatch") != "42" {
			t.Error("missing generation pin")
		}
		switch mode {
		case "bad":
			io.WriteString(w, "PGDMP fixture fail")
		case "stale":
			w.WriteHeader(http.StatusPreconditionFailed)
		default:
			io.WriteString(w, "PGDMP fixture data")
		}
	}))
	defer server.Close()
	s.Cloud(&GCS{base: server.URL, client: server.Client(), token: func() (string, error) { return "fixture", nil }})
	in := RestoreRequest{BackupID: b.ID, InstanceID: id, Database: "newdb", ConfirmName: "newdb", UseCloud: true}
	for _, m := range []string{"bad", "stale", "good"} {
		mode = m
		err = s.restore(t.Context(), in)
		if (err == nil) != (m == "good") {
			t.Fatal(m, err)
		}
	}
	if source.creates != 1 {
		t.Fatal("unverified cloud archive modified target")
	}
	matches, _ := filepath.Glob(filepath.Join(s.dir, "cloud-restore-*.partial"))
	if len(matches) != 0 {
		t.Fatal(matches)
	}
}

func TestM28RestoreFromStagedSet(t *testing.T) {
	s, source, tools, id := fixture(t)
	root := t.TempDir()
	s.SetRoot(root)
	if err := os.WriteFile(filepath.Join(root, "marker"), []byte("recover me"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := s.backup(t.Context(), platform.RandomToken(), Request{InstanceID: id, Database: "app"})
	if err != nil {
		t.Fatal(err)
	}
	set := platform.RandomToken()
	if err = s.createSet(t.Context(), set, SetRequest{BackupID: b.ID, Files: []string{"marker"}}); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(s.path(b.ID)); err != nil {
		t.Fatal(err)
	}
	job := platform.RandomToken()
	if err = s.restoreSet(t.Context(), job, SetRestoreRequest{SetID: set, InstanceID: id, Database: "newdb", ConfirmName: "newdb"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(s.dir, "staged-"+job, "files", "marker"))
	if err != nil || string(got) != "recover me" || source.creates != 1 || tools.restores != 1 {
		t.Fatal(string(got), err)
	}
}

func TestM25CloudAndLocalExpiry(t *testing.T) {
	s, _, tools, id := fixture(t)
	ctx := t.Context()
	schedule, dest := platform.RandomToken(), platform.RandomToken()
	if _, err := s.db.ExecContext(ctx, "INSERT INTO schedules(id,instance_id,database_name,actor,zone,hour,minute,local_days,cloud_days,next_run,enabled,destination_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", schedule, id, "app", "operator", "UTC", 0, 0, 7, 30, time.Now().Unix(), true, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO destinations VALUES(?,?,?)", dest, "fixture-bucket", ""); err != nil {
		t.Fatal(err)
	}
	old, err := s.backup(ctx, platform.RandomToken(), Request{InstanceID: id, Database: "app", ScheduleID: schedule})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.backup(ctx, platform.RandomToken(), Request{InstanceID: id, Database: "app", ScheduleID: schedule})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE backup_sets SET created_at=?,remote_destination=?,remote_generation='42',remote_manifest_generation='43' WHERE id=?", fresh.CreatedAt.AddDate(0, 0, -8).Unix(), dest, old.ID); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(Request{InstanceID: id, Database: "app", ScheduleID: schedule})
	if err != nil {
		t.Fatal(err)
	}
	tools.fail = true
	result := s.Execute(ctx, platform.Job{ID: platform.RandomToken(), Operation: "backup.create", Payload: raw})
	tools.fail = false
	if result.State != "failed" {
		t.Fatal("failed dump was not reported", result)
	}
	if _, err = os.Stat(s.path(old.ID)); err != nil {
		t.Fatal("failed dump expired the previous local copy", err)
	}
	deletes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("generation") != "42" || r.URL.Query().Get("ifGenerationMatch") != "42" {
				t.Error("cloud-only retrieval did not pin the recorded generation")
			}
			_, _ = io.WriteString(w, "PGDMP fixture data")
			return
		}
		deletes++
		wantGeneration := "43"
		if strings.HasSuffix(r.URL.Path, ".dump") {
			wantGeneration = "42"
		}
		if r.Method != "DELETE" || !strings.Contains(r.URL.Path, old.ID) || r.URL.Query().Get("ifGenerationMatch") != wantGeneration {
			t.Error("unexpected deletion")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	s.Cloud(&GCS{base: server.URL, client: server.Client(), token: func() (string, error) { return "fixture", nil }})
	if err = s.retainCloud(ctx, fresh, dest); err == nil || deletes != 0 {
		t.Fatal("expiry without fresh copy", err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE backup_sets SET remote_destination=?,remote_generation='44',remote_manifest_generation='45' WHERE id=?", dest, fresh.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.retainCloud(ctx, fresh, dest); err != nil || deletes != 0 {
		t.Fatal("cloud copy expired before its deadline", deletes, err)
	}
	if err = s.retain(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	cloudOnly, err := s.get(ctx, old.ID)
	if err != nil || !cloudOnly.LocalExpired || cloudOnly.RemoteGeneration != "42" {
		t.Fatal("independent local expiry lost cloud metadata", cloudOnly, err)
	}
	if _, err = os.Stat(s.path(old.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired local artifact remains", err)
	}
	f, cleanup, err := s.fetchCloud(ctx, cloudOnly)
	if err != nil {
		t.Fatal("expired local copy is no longer recoverable from cloud", err)
	}
	f.Close()
	cleanup()
	if _, err = s.db.ExecContext(ctx, "UPDATE backup_sets SET created_at=? WHERE id=?", fresh.CreatedAt.AddDate(0, 0, -40).Unix(), old.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.retainCloud(ctx, fresh, dest); err != nil || deletes != 2 {
		t.Fatal(deletes, err)
	}
	if _, err = s.get(ctx, old.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("catalog entry remains after both copies expired", err)
	}
	if f, err := s.verifiedFile(ctx, fresh); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
}

func (f *fakeTools) ArchiveSource(ctx context.Context, path string) (string, int, error) {
	return "18.1", 18, f.List(ctx, path)
}
func TestM27TrustedImport(t *testing.T) {
	s, _, _, id := fixture(t)
	payload := "PGDMP fixture data"
	hash := sha256.Sum256([]byte(payload))
	checksum := hex.EncodeToString(hash[:])
	if _, err := s.importArchive(t.Context(), id, "app", checksum, strings.NewReader(payload+"bad")); err == nil {
		t.Fatal("wrong checksum accepted")
	}
	b, err := s.importArchive(t.Context(), id, "app", checksum, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.restore(t.Context(), RestoreRequest{BackupID: b.ID, InstanceID: id, Database: "restored", ConfirmName: "restored"}); err != nil {
		t.Fatal(err)
	}
}
