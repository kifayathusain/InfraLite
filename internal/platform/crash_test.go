package platform

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The child runs the real job worker against disposable SQLite, simulating an
// irreversible fixture file write, then the parent kills only its own child.
func TestJobProcessCrashRecovery(t *testing.T) {
	if dir := os.Getenv("INFRALITE_CRASH_CHILD_DIR"); dir != "" {
		if os.Getenv("INFRALITE_TEST_CRASH") != "1" {
			t.Fatal("fixture not explicitly enabled")
		}
		db, err := OpenState(t.Context(), Config{Mode: "demo", DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		worker := NewJobs(db, func(ctx context.Context, job Job) JobResult {
			f, err := os.OpenFile(filepath.Join(dir, "fixture-marker"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return JobResult{State: "failed", Message: "fixture marker already exists"}
			}
			if _, err = f.WriteString("one side effect"); err != nil {
				f.Close()
				return JobResult{State: "failed", Message: "fixture write failed"}
			}
			if err = f.Sync(); err != nil {
				f.Close()
				return JobResult{State: "failed", Message: "fixture sync failed"}
			}
			f.Close()
			<-ctx.Done()
			return JobResult{State: "needs_review", Message: "interrupted"}
		}, func(err error) { t.Error(err) })
		if _, err = worker.Submit(t.Context(), Administrator, "fixture.write", "fixture", "one", "fixture", nil); err != nil {
			t.Fatal(err)
		}
		worker.Run(t.Context())
		return
	}
	if os.Getenv("INFRALITE_TEST_CRASH") != "1" {
		t.Skip("opt-in child-process crash fixture")
	}
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^TestJobProcessCrashRecovery$")
	child.Env = append(os.Environ(), "INFRALITE_CRASH_CHILD_DIR="+root)
	if err = child.Start(); err != nil {
		t.Fatal("child launch failed", err)
	}
	defer func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	}()
	marker := filepath.Join(root, "fixture-marker")
	for {
		if data, err := os.ReadFile(marker); err == nil && string(data) == "one side effect" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("child did not enter operation")
		case <-time.After(30 * time.Millisecond):
		}
	}
	if err = child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	db, err := OpenState(t.Context(), Config{Mode: "demo", DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	jobs := NewJobs(db, func(context.Context, Job) JobResult { t.Fatal("destructive fixture replayed"); return JobResult{} }, func(err error) { t.Error(err) })
	if err = jobs.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	var state string
	var count int
	if err = db.QueryRow("SELECT state FROM jobs WHERE operation='fixture.write'").Scan(&state); err != nil || state != "needs_review" {
		t.Fatal(state, err)
	}
	if err = db.QueryRow("SELECT count(*) FROM jobs WHERE state IN ('queued','running')").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "one side effect" {
		t.Fatal("fixture marker lost", err)
	}
}
