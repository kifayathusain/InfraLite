package backups

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/postgres"
)

func dueSchedule(t *testing.T, fx localPostgresFixture, dest string) (Request, time.Time) {
	t.Helper()
	schedule := platform.RandomToken()
	now := time.Now().UTC()
	_, err := fx.service.db.ExecContext(fx.ctx, `INSERT INTO schedules(
		id,instance_id,database_name,actor,zone,hour,minute,local_days,cloud_days,next_run,enabled,destination_id)
		VALUES(?,?,?,?,'Asia/Kolkata',2,0,1,30,?,1,?)`, schedule, fx.instanceID, fx.sourceName,
		platform.Administrator, now.AddDate(0, 0, -4).Unix(), dest)
	if err != nil {
		t.Fatal(err)
	}
	return Request{InstanceID: fx.instanceID, Database: fx.sourceName, ScheduleID: schedule, DestinationID: dest}, now
}

func olderDump(t *testing.T, fx localPostgresFixture, in Request, at time.Time) Backup {
	t.Helper()
	b, err := fx.service.backup(fx.ctx, platform.RandomToken(), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fx.service.db.ExecContext(fx.ctx, "UPDATE backup_sets SET created_at=? WHERE id=?", at.Unix(), b.ID); err != nil {
		t.Fatal(err)
	}
	return b
}

func waitScheduleTest(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("scheduled operation did not reach the expected state")
}

func runScheduleWorker(t *testing.T, s *Service) func() {
	t.Helper()
	s.jobs.Execute = s.Execute
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.jobs.Run(ctx)
	}()
	stop := func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return stop
}

func TestLocalPostgresScheduledBackup(t *testing.T) {
	fx := newLocalPostgresFixture(t)
	s, ctx := fx.service, fx.ctx
	dest := platform.RandomToken()
	if _, err := s.db.ExecContext(ctx, "INSERT INTO destinations VALUES(?,?,?)", dest, "fixture-bucket", ""); err != nil {
		t.Fatal(err)
	}
	in, now := dueSchedule(t, fx, dest)
	old := olderDump(t, fx, in, now.AddDate(0, 0, -2))
	protected := olderDump(t, fx, in, now.AddDate(0, 0, -3))
	var allowUpload atomic.Bool
	var generations atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			if !allowUpload.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Location", "http://"+r.Host+"/session")
		case http.MethodPut:
			hash := crc32.New(crc32.MakeTable(crc32.Castagnoli))
			size, err := io.Copy(hash, r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(objectMetadata{
				Generation: strconv.FormatInt(generations.Add(1), 10),
				CRC:        base64.StdEncoding.EncodeToString(hash.Sum(nil)),
				Size:       strconv.FormatInt(size, 10),
			})
		default:
			t.Error("unexpected request to storage fixture", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	s.Cloud(&GCS{base: server.URL, client: server.Client(), token: func() (string, error) { return "fixture", nil }})

	if err := s.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := s.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.jobs.Submit(ctx, platform.Administrator, "backup.create", "postgres:"+fx.instanceID, "overlap", "", in); !errors.Is(err, platform.ErrJobConflict) {
		t.Fatal("due backup did not hold the instance lock", err)
	}
	stop := runScheduleWorker(t, s)
	var failedID, state string
	waitScheduleTest(t, func() bool {
		err := s.db.QueryRowContext(ctx, "SELECT id,state FROM jobs WHERE operation='backup.create'").Scan(&failedID, &state)
		return err == nil && state == "failed"
	})
	stop()
	var eventCount int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM job_events WHERE job_id=? AND state='failed'", failedID).Scan(&eventCount); err != nil || eventCount != 1 {
		t.Fatal("missing failed upload event", eventCount, err)
	}
	b, err := s.get(ctx, failedID)
	if err != nil || b.RemoteDestination != "" {
		t.Fatal("failed upload did not leave its local backup", err)
	}
	for _, b := range []Backup{old, protected} {
		f, err := s.verifiedFile(ctx, b)
		if err != nil {
			t.Fatal("failed upload removed a prior archive", err)
		}
		f.Close()
	}

	// Represent a restore already holding the archive on another instance.
	restore, err := s.jobs.Submit(ctx, platform.Administrator, "backup.restore", "postgres:"+platform.RandomToken(), "restore", "", RestoreRequest{BackupID: protected.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE jobs SET state='running' WHERE id=?", restore.ID); err != nil {
		t.Fatal(err)
	}
	allowUpload.Store(true)
	next := now.AddDate(0, 0, 1)
	if err = s.Tick(ctx, next); err != nil {
		t.Fatal(err)
	}
	stop = runScheduleWorker(t, s)
	var freshID string
	waitScheduleTest(t, func() bool {
		return s.db.QueryRowContext(ctx, "SELECT id FROM jobs WHERE operation='backup.create' AND state='succeeded'").Scan(&freshID) == nil
	})
	stop()
	if _, err = s.get(ctx, old.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expired local backup remains in history", err)
	}
	if _, err = os.Stat(s.path(old.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired local file remains", err)
	}
	fresh, err := s.get(ctx, freshID)
	if err != nil || fresh.RemoteDestination != dest || generations.Load() != 2 {
		t.Fatal("verified archive and manifest were not recorded", fresh, err)
	}
	for _, b := range []Backup{protected, fresh} {
		f, err := s.verifiedFile(ctx, b)
		if err != nil {
			t.Fatal("retention removed a protected or fresh archive", err)
		}
		f.Close()
	}
	var count int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE operation='backup.create'").Scan(&count); err != nil || count != 2 {
		t.Fatal("scheduler did not submit exactly one job per due tick", count, err)
	}
}

func TestLocalPostgresScheduledRestart(t *testing.T) {
	if dir := os.Getenv("INFRALITE_TEST_SCHEDULE_CHILD_STATE"); dir != "" {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		s := reopenLocalBackupService(t, ctx, dir)
		s.jobs.Execute = s.Execute
		s.jobs.Run(ctx)
		t.Fatal("fixture worker should be interrupted by its parent")
	}

	fx := newLocalPostgresFixture(t)
	s, ctx := fx.service, fx.ctx
	in, now := dueSchedule(t, fx, "")
	old := olderDump(t, fx, in, now.AddDate(0, 0, -2))
	if err := s.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := s.db.QueryRowContext(ctx, "SELECT id FROM jobs WHERE operation='backup.create'").Scan(&id); err != nil {
		t.Fatal(err)
	}

	u := fx.url
	u.Path = "/" + fx.sourceName
	db, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "LOCK TABLE parent IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.dir)
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLocalPostgresScheduledRestart$")
	child.Env = append(os.Environ(), "INFRALITE_TEST_SCHEDULE_CHILD_STATE="+dir)
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	}()
	waitScheduleTest(t, func() bool {
		var blocked bool
		err := fx.admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname=$1 AND application_name='pg_dump' AND wait_event_type='Lock')`, fx.sourceName).Scan(&blocked)
		return err == nil && blocked
	})
	if err = child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exited *exec.ExitError
	if err = child.Wait(); !errors.As(err, &exited) {
		t.Fatal("worker did not exit after interruption", err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenLocalBackupService(t, ctx, dir)
	if err = s.jobs.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Tick(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var state string
	if err = s.db.QueryRowContext(ctx, "SELECT state FROM jobs WHERE id=?", id).Scan(&state); err != nil || state != "needs_review" {
		t.Fatal("interrupted backup state", state, err)
	}
	var count int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM jobs").Scan(&count); err != nil || count != 1 {
		t.Fatal("the same occurrence was submitted again", count, err)
	}
	if _, err = s.get(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("interrupted backup was published", err)
	}
	f, err := s.verifiedFile(ctx, old)
	if err != nil {
		t.Fatal("interruption removed the previous good archive", err)
	}
	f.Close()
}

func reopenLocalBackupService(t *testing.T, ctx context.Context, dir string) *Service {
	t.Helper()
	db, err := platform.OpenState(ctx, platform.Config{DataDir: dir, Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secrets := platform.NewSecrets(filepath.Join(dir, "key"))
	jobs := platform.NewJobs(db, nil, func(err error) { t.Error(err) })
	s := New(db, jobs, postgres.New(db, secrets, nil, jobs), CLI{}, filepath.Join(dir, "archives"))
	s.Secrets(secrets)
	return s
}
