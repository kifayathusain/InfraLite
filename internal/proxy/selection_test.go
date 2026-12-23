package proxy

import (
	"context"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"net/http/httptest"
	"strings"
	"testing"
)

type choiceFixture struct {
	*fixture
	operator bool
}

func (f *choiceFixture) OperatorSelected() bool { return f.operator }
func (f *choiceFixture) Candidates(context.Context) ([]docker.Item, error) {
	return []docker.Item{{ID: f.target.ID, Name: f.target.Name}}, nil
}
func (f *choiceFixture) InspectCandidate(ctx context.Context, id string) (docker.CaddyTarget, error) {
	if id != f.target.ID {
		return docker.CaddyTarget{}, ErrInvalid
	}
	return f.target, nil
}
func TestInspectionSelection(t *testing.T) {
	_, base := makeFixture(t)
	base.target.Explicit = false
	f := &choiceFixture{fixture: base}
	ctx := t.Context()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	newService := func() *Service { s := New(f, f.dir, ""); s.Mutations(db, nil, t.TempDir(), nil); return s }
	s := newService()
	post := func(save string) int {
		r := httptest.NewRequest("POST", "/proxy/targets", strings.NewReader(`{"id":"`+base.target.ID+`","expected":"","save":`+save+"}"))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.selectTarget(w, r)
		return w.Code
	}
	if post("false") != 200 {
		t.Fatal("test")
	}
	if id, err := s.selection(ctx); err != nil || id != "" {
		t.Fatal("test saved selection")
	}
	if post("true") != 200 || post("true") != 409 {
		t.Fatal("stale selection")
	}
	v := newService().inspect(ctx).view
	if !v.Available || !v.ReadOnly || v.Target.ID != base.target.ID {
		t.Fatal(v)
	}
	f.operator = true
	if post("false") != 409 {
		t.Fatal("environment precedence")
	}
}
