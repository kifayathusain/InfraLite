package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type mutationFixture struct {
	*fixture
	live          []byte
	validate      func(string) error
	reloadFailure bool
}

func (f *mutationFixture) Adapt(_ context.Context, t docker.CaddyTarget, name string) ([]byte, error) {
	rel := strings.TrimPrefix(name, t.MountDestination+"/")
	root := filepath.Join(f.dir, filepath.FromSlash(path.Dir(rel)))
	snap, err := collect(root, path.Base(rel))
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"config": fingerprint(snap.files)})
}
func (f *mutationFixture) Live(context.Context, docker.CaddyTarget) ([]byte, error) {
	return f.live, nil
}
func (f *mutationFixture) Validate(_ context.Context, _ docker.CaddyTarget, p string) error {
	if f.validate != nil {
		return f.validate(p)
	}
	return nil
}
func (f *mutationFixture) Reload(ctx context.Context, t docker.CaddyTarget, p string) error {
	if f.reloadFailure {
		f.reloadFailure = false
		return ErrUnavailable
	}
	raw, err := f.Adapt(ctx, t, p)
	if err == nil {
		f.live = raw
	}
	return err
}

type probeFunc func(string, string, string, string) (bool, error)

func (p probeFunc) Probe(_ context.Context, host, pth, redirect, tlsMode string) (bool, error) {
	return p(host, pth, redirect, tlsMode)
}
func newMutationFixture(t *testing.T) (*Service, *mutationFixture, Proposal) {
	t.Helper()
	ctx := context.Background()
	_, f := makeFixture(t)
	runtime := &mutationFixture{fixture: f}
	runtime.live, _ = runtime.Adapt(ctx, f.target, f.target.Config)
	service := New(runtime, f.dir, f.target.MountSource)
	service.Editor([]string{"manager.test"}, []string{"fixture-app:8080"})
	data := t.TempDir()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: data})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	service.Mutations(db, nil, data, probeFunc(func(string, string, string, string) (bool, error) { return false, nil }))
	return service, runtime, Proposal{Action: "save", Route: Route{Domain: "new.test", Upstream: "fixture-app", Port: 8080, TLS: "http", Enabled: true}}
}
func TestApplyFailureStagesAndRecovery(t *testing.T) {
	ctx := context.Background()
	for _, test := range []string{"validation", "external-drift", "partial-write", "reload", "probe", "recovery-failure", "success"} {
		t.Run(test, func(t *testing.T) {
			s, f, in := newMutationFixture(t)
			plan, err := s.prepare(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(f.dir, "Caddyfile")
			before, _ := os.ReadFile(source)
			live := append([]byte(nil), f.live...)
			switch test {
			case "validation":
				f.validate = func(string) error { return ErrUnsafe }
			case "external-drift":
				f.validate = func(name string) error {
					if strings.Contains(name, ".infralite-stage-") {
						writeFixture(t, f.dir, "Caddyfile", string(before)+"\n# externally edited\n")
					}
					return nil
				}
			case "partial-write", "recovery-failure":
				count := 0
				s.mutate.writeFile = func(root string, c change, restore bool) error {
					if !restore {
						count++
						if count == 2 {
							return ErrUnavailable
						}
					} else if test == "recovery-failure" {
						return ErrUnavailable
					}
					return applyFile(root, c, restore)
				}
			case "reload":
				f.reloadFailure = true
			case "probe":
				s.mutate.prober = probeFunc(func(string, string, string, string) (bool, error) { return false, ErrUnavailable })
			}
			result := s.commit(ctx, plan, platform.RandomToken(), platform.Administrator)
			actual, _ := os.ReadFile(source)
			switch test {
			case "success":
				if result.State != "succeeded" || string(before) == string(actual) {
					t.Fatalf("success: %+v", result)
				}
			case "external-drift":
				if result.State != "failed" || !strings.Contains(string(actual), "externally edited") {
					t.Fatalf("drift was clobbered: %+v", result)
				}
			case "recovery-failure":
				if result.State != "needs_review" {
					t.Fatalf("recovery: %+v", result)
				}
			default:
				if result.State != "failed" || string(before) != string(actual) || !sameJSON(live, f.live) {
					t.Fatalf("rollback did not preserve bytes and active config: %+v", result)
				}
			}
		})
	}
}
func TestInterruptedWritesRestoreOnRestart(t *testing.T) {
	ctx := context.Background()
	s, f, in := newMutationFixture(t)
	p, err := s.prepare(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	j := journal{Target: f.target, HostRoot: f.target.MountSource, Root: p.current.files.root, Before: p.current.files.files, After: p.after, ActiveBefore: f.live}
	j.Changes = fileChanges(j.Before, j.After)
	id := platform.RandomToken()
	if err = s.saveJournal(id, j); err != nil {
		t.Fatal(err)
	}
	if _, err = s.mutate.db.Exec("INSERT INTO proxy_revisions(id,job_id,actor,before_hash,after_hash,state,created_at) VALUES(?,?,?,?,?,'writing',1)", id, "fixture", "admin", fingerprint(j.Before), fingerprint(j.After)); err != nil {
		t.Fatal(err)
	}
	if err = applyFile(s.root, j.Changes[0], false); err != nil {
		t.Fatal(err)
	}
	if err = s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	actual, err := collect(s.root, j.Root)
	if err != nil || !fileMapEqual(actual.files, j.Before) {
		t.Fatal("original bytes were not restored", err)
	}
	var state string
	if err = s.mutate.db.QueryRow("SELECT state FROM proxy_revisions WHERE id=?", id).Scan(&state); err != nil || state != "rolled_back" {
		t.Fatalf("state %s %v", state, err)
	}
}
func TestAtomicWriteRefusesExternalEdit(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "Caddyfile", "modified")
	if err := applyFile(dir, change{Name: "Caddyfile", HadBefore: true, HasAfter: true, Before: []byte("old"), After: []byte("new"), Mode: 0644}, false); !errors.Is(err, ErrDrift) {
		t.Fatal(err)
	}
}
