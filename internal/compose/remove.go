package compose

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type containerRemover interface {
	Container(context.Context, string) (docker.Container, error)
	Change(context.Context, string, docker.Change) error
}

type removeContainerInput struct {
	ID           string `json:"containerId"`
	Revision     int    `json:"expectedRevision"`
	Confirmation string `json:"confirmation,omitempty"`
	ConfirmName  string `json:"confirmName,omitempty"`
}

type removeContainerPlan struct {
	Container       docker.Container        `json:"container"`
	Revision        int                     `json:"expectedRevision"`
	Confirmation    string                  `json:"confirmation"`
	Impact          string                  `json:"impact"`
	Routes          []docker.ContainerRoute `json:"routes,omitempty"`
	RoutesAvailable bool                    `json:"routesAvailable"`
}

func (s *Service) containerRemoval(ctx context.Context, projectID, actor string, in removeContainerInput) (stored, removeContainerPlan, error) {
	var plan removeContainerPlan
	p, err := s.get(ctx, projectID)
	if err != nil {
		return p, plan, err
	}
	if p.Revision != in.Revision {
		return p, plan, ErrDrift
	}
	engine, ok := s.inventory.(containerRemover)
	if !ok {
		return p, plan, ErrUnavailable
	}
	doc, err := s.load(p.Name, p.Source)
	if err != nil || doc.fingerprint != p.fingerprint {
		return p, plan, ErrDrift
	}
	groups, err := s.groups(ctx)
	if err != nil {
		return p, plan, ErrUnavailable
	}
	members := groups[p.Name]
	if !slices.Equal(ids(members), p.observed) || matches(doc.spec, members) != nil || !slices.Contains(p.observed, in.ID) {
		return p, plan, ErrDrift
	}
	c, err := engine.Container(ctx, in.ID)
	if err != nil {
		return p, plan, err
	}
	if c.ID != in.ID || c.ComposeProject != p.Name || c.Ownership != "discovered" || !slices.Contains([]string{"exited", "created", "dead"}, c.State) {
		return p, plan, ErrDrift
	}
	if _, ok := doc.spec.Services[c.ComposeService]; !ok {
		return p, plan, ErrDrift
	}
	evidence, _ := json.Marshal([]any{actor, p.ID, p.Revision, p.fingerprint, c})
	hash := hmac.New(sha256.New, []byte(s.key))
	hash.Write(evidence)
	return p, removeContainerPlan{
		Container: c, Revision: p.Revision, Confirmation: hex.EncodeToString(hash.Sum(nil)),
		Impact: "Removes one stopped container and its writable layer. Compose source, routes, volumes, bind-mounted files and images are preserved. Applying the project can recreate this service.",
	}, nil
}

func (s *Service) previewContainerRemoval(w http.ResponseWriter, r *http.Request) {
	if !s.hold(w, r) {
		return
	}
	defer s.mutations.Unlock()
	var input removeContainerInput
	if !platform.Decode(w, r, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	_, plan, err := s.containerRemoval(ctx, chi.URLParam(r, "id"), platform.Actor(ctx), input)
	if err != nil {
		problem(w, r, err)
		return
	}
	if s.routes != nil {
		plan.Routes, err = s.routes(ctx, plan.Container)
		plan.RoutesAvailable = err == nil
	}
	platform.JSON(w, 200, plan)
}

func (s *Service) removeContainer(w http.ResponseWriter, r *http.Request) {
	var input removeContainerInput
	if !platform.Decode(w, r, &input) {
		return
	}
	if len(input.ID) != 64 || len(input.Confirmation) != 64 || len(input.ConfirmName) > 256 || input.Revision < 1 {
		problem(w, r, ErrInvalid)
		return
	}
	platform.Queue(w, r, s.jobs, "compose.remove", "compose:"+chi.URLParam(r, "id"), input)
}

func (s *Service) executeContainerRemoval(ctx context.Context, job platform.Job) platform.JobResult {
	var input removeContainerInput
	if json.Unmarshal(job.Payload, &input) != nil {
		return platform.JobResult{State: "failed", Message: "Invalid Compose removal request."}
	}
	p, plan, err := s.containerRemoval(ctx, strings.TrimPrefix(job.Target, "compose:"), job.Actor, input)
	if err != nil || !hmac.Equal([]byte(input.Confirmation), []byte(plan.Confirmation)) || input.ConfirmName != plan.Container.Name {
		return platform.JobResult{State: "failed", Message: "The project or stopped container changed. Refresh the project and request a new removal preview."}
	}
	engine := s.inventory.(containerRemover)
	if err := engine.Change(ctx, plan.Container.ID, docker.Change{Action: "remove"}); err != nil {
		return platform.JobResult{State: "needs_review", Message: "Docker did not confirm removal. Refresh the project and inspect its current members."}
	}
	groups, err := s.groups(ctx)
	remaining := slices.DeleteFunc(slices.Clone(p.observed), func(id string) bool { return id == input.ID })
	if err != nil || !slices.Equal(ids(groups[p.Name]), remaining) {
		return platform.JobResult{State: "needs_review", Message: "The container was removed. Review the current project membership before accepting changes."}
	}
	encoded, _ := json.Marshal(remaining)
	updated, err := s.db.ExecContext(ctx, "UPDATE projects SET containers=?,revision=revision+1 WHERE id=? AND revision=?", encoded, p.ID, p.Revision)
	if err != nil {
		return platform.JobResult{State: "needs_review", Message: "The container was removed. Project membership could not be saved."}
	}
	if n, err := updated.RowsAffected(); err != nil || n != 1 {
		return platform.JobResult{State: "needs_review", Message: "The container was removed. The saved project changed."}
	}
	return platform.JobResult{State: "succeeded", Message: "The stopped Compose container was removed. Persistent data was preserved."}
}
