package applications

import (
	"context"
	"database/sql"
	"errors"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/registry"
)

func shadowAllowed(before, after Config) bool {
	if before.HostPort != 0 || after.HostPort != 0 {
		return false
	}
	for _, c := range []Config{before, after} {
		for _, m := range c.Mounts {
			if !m.ReadOnly {
				return false
			}
		}
	}
	return true
}

type releasePlan struct {
	Config   Config              `json:"config"`
	Image    registry.Resolution `json:"image"`
	Strategy string              `json:"strategy"`
	Downtime bool                `json:"downtime"`
	previous Deployment
}

func (s *Service) release(ctx context.Context, a App, in deployInput) (releasePlan, error) {
	plan := releasePlan{Config: a.Config, Strategy: "initial"}
	if a.Revision != in.Revision {
		return plan, errConflict
	}
	if in.Mode == "" {
		in.Mode = "apply"
	}
	if a.Active != "" {
		old, err := s.deployRecord(ctx, a.Active)
		if err != nil {
			return plan, err
		}
		if old.AppID != a.ID || old.State != "active" {
			return plan, errConflict
		}
		plan.previous = old
		if _, err := s.engine.Workload(ctx, identity(old)); errors.Is(err, docker.ErrMissing) {
			plan.previous = Deployment{}
		} else if err != nil {
			return plan, err
		}
	} else if in.Mode == "redeploy" {
		return plan, errConflict
	}
	var pinned Deployment
	switch in.Mode {
	case "apply":
		if plan.previous.ID != "" && a.Revision == plan.previous.Revision {
			return plan, errConflict
		}
		if plan.previous.ID != "" && plan.previous.Config.imageRequest() == a.Config.imageRequest() {
			pinned = plan.previous
		}
	case "upgrade":
		plan.Config.ImageDigest = ""
	case "redeploy":
		prior, err := s.deployRecord(ctx, a.Active)
		if err != nil {
			return plan, err
		}
		pinned = prior
		plan.Config = pinned.Config
	case "rollback":
		if !validID.MatchString(in.SourceID) {
			return plan, errInvalid
		}
		prior, err := s.deployRecord(ctx, in.SourceID)
		if err != nil {
			return plan, err
		}
		if prior.AppID != a.ID || prior.State != "retired" {
			return plan, errConflict
		}
		pinned = prior
		plan.Config = prior.Config
	default:
		return plan, errInvalid
	}
	if err := s.validate(ctx, plan.Config); err != nil {
		return plan, err
	}
	if _, _, err := s.workloadSettings(ctx, a, plan.Config, false); err != nil {
		return plan, err
	}
	request := plan.Config.imageRequest()
	if in.Mode == "upgrade" && request.Policy != "never" {
		request.Policy = "always"
	}
	if pinned.ID != "" {
		request = registry.ImageRequest{Reference: pinned.ImageID, Policy: "never"}
	}
	if pinned.ID == "" && in.ExpectedDigest != "" {
		request.ExpectedDigest = in.ExpectedDigest
	}
	image, err := s.images.Resolve(ctx, request)
	if err != nil {
		return plan, err
	}
	if pinned.ID != "" {
		image.Digest = pinned.Digest
	}
	if in.ExpectedDigest != "" && image.Digest != in.ExpectedDigest {
		return plan, errConflict
	}
	plan.Image = image
	if plan.previous.ID != "" {
		if shadowAllowed(plan.previous.Config, plan.Config) {
			plan.Strategy = "candidate"
		} else {
			plan.Strategy = "stop-start"
			plan.Downtime = true
			if plan.previous.Config.Domains != nil {
				return plan, errPublication
			}
		}
	}
	return plan, nil
}
func (s *Service) releasePreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var in deployInput
	if !platform.Decode(w, r, &in) {
		return
	}
	app, err := s.app(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	plan, err := s.release(ctx, app, in)
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, plan)
}
func (s *Service) rollback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in deployInput
	if !platform.Decode(w, r, &in) {
		return
	}
	target, err := s.deployRecord(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if target.State != "retired" {
		problem(w, r, errConflict)
		return
	}
	if target.AppID == "" {
		problem(w, r, sql.ErrNoRows)
		return
	}
	in.Mode, in.SourceID = "rollback", target.ID
	platform.Queue(w, r, s.jobs, "app.deploy", "app:"+target.AppID, in)
}

func (s *Service) Observe(ctx context.Context, job platform.Job) string {
	if job.Operation == "app.delete" {
		return "Review remaining deployment containers and Caddy routes before retrying deletion."
	}
	candidate, err := readDeployment(s.db.QueryRowContext(ctx, "SELECT "+deploymentColumns+" FROM deployments WHERE job_id=?", job.ID))
	if err != nil {
		return "No deployment container identity was recorded."
	}
	if candidate.ContainerID == "" {
		return "A deployment record exists without a confirmed container."
	}
	actual, err := s.engine.Workload(ctx, identity(candidate))
	if err != nil {
		return "The candidate identity could not be verified."
	}
	a, err := s.app(ctx, candidate.AppID)
	if err == nil && a.Active == candidate.ID && actual.Running {
		return "The candidate is recorded active and was running when checked."
	}
	if actual.Running {
		return "A candidate was still running. Check its network alias and the previous workload before retrying."
	}
	return "The recorded candidate was stopped when checked."
}
