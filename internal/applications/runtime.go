package applications

import (
	"context"
	"database/sql"
	"errors"

	"github.com/kifayathusain/InfraLite/internal/docker"
)

// ControlContainer checks the deployment's exact Docker identity and limits retired deployments to removal.
func (s *Service) ControlContainer(ctx context.Context, c docker.Container, action string, apply func() error) error {
	id := c.WorkloadIdentity()
	a, err := s.app(ctx, id.AppID)
	if errors.Is(err, sql.ErrNoRows) {
		return docker.ErrOwnership
	}
	if err != nil {
		return docker.ErrUnavailable
	}
	d, err := s.deployRecord(ctx, id.DeploymentID)
	if errors.Is(err, sql.ErrNoRows) {
		return docker.ErrOwnership
	}
	if err != nil {
		return docker.ErrUnavailable
	}
	active := a.Active == d.ID && d.State == "active"
	if identity(d) != id || d.ImageID != c.ImageID || (!active && (action != "remove" || d.State != "retired")) {
		return docker.ErrOwnership
	}
	switch action {
	case "start", "stop", "restart", "pause", "resume", "remove":
	default:
		return docker.ErrOwnership
	}
	actual, err := s.engine.Workload(ctx, id)
	if err != nil {
		return err
	}
	if actual.ImageID != d.ImageID {
		return docker.ErrConflict
	}
	if apply == nil {
		return nil
	}
	if action == "start" {
		_, mounts, err := s.workloadSettings(ctx, a, d.Config, false)
		if err != nil {
			return docker.ErrConflict
		}
		if err := s.writerAvailable(ctx, mounts); err != nil {
			return err
		}
	}
	if err := apply(); err != nil {
		return err
	}

	if active && action == "remove" {
		if err := s.retireRemoved(ctx, a, d); err != nil {
			return docker.ErrUnavailable
		}
	}
	return nil
}

func (s *Service) retireRemoved(ctx context.Context, a App, d Deployment) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	update, err := tx.ExecContext(ctx, "UPDATE apps SET active_deployment=NULL,revision=revision+1 WHERE id=? AND active_deployment=?", a.ID, d.ID)
	if err != nil {
		return err
	}
	if n, err := update.RowsAffected(); err != nil || n != 1 {
		return errConflict
	}
	if _, err := tx.ExecContext(ctx, "UPDATE deployments SET state='retired' WHERE id=? AND app_id=?", d.ID, a.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func containerIndex(items []docker.Container) map[string]docker.Container {
	byID := make(map[string]docker.Container, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	return byID
}

func (s *Service) runtime(ctx context.Context, a *App, containers map[string]docker.Container, inventoryErr error) {
	var operation, state, containerID, depID, imageID, prior string
	err := s.db.QueryRowContext(ctx, `SELECT
  COALESCE((SELECT operation FROM jobs WHERE (target='app:'||a.id OR target=d.container_id) AND operation IN ('app.deploy','app.delete','container.remove') AND state IN ('queued','running') ORDER BY rowid DESC LIMIT 1),''),
  COALESCE(d.state,''),COALESCE(d.container_id,''),COALESCE(d.id,''),COALESCE(d.image_id,''),
  COALESCE((SELECT state FROM deployments WHERE app_id=a.id ORDER BY rowid DESC LIMIT 1),'')
  FROM apps a LEFT JOIN deployments d ON d.id=a.active_deployment WHERE a.id=?`, a.ID).Scan(&operation, &state, &containerID, &depID, &imageID, &prior)
	switch {
	case err != nil:
		a.Runtime = "unavailable"
	case operation == "app.delete" || operation == "container.remove":
		a.Runtime = "removing"
	case operation == "app.deploy":
		a.Runtime = "deploying"
	case a.Active == "":
		a.Runtime = "draft"
		if prior == "failed" || prior == "needs_review" {
			a.Runtime = "failed"
		}
		if prior == "retired" {
			a.Runtime = "missing"
		}
	case inventoryErr != nil:
		a.Runtime = "unavailable"
	default:
		c := containers[containerID]
		if state != "active" || c.WorkloadIdentity() != (docker.WorkloadIdentity{AppID: a.ID, DeploymentID: depID, ContainerID: containerID}) || c.ImageID != imageID {
			a.Runtime = "missing"
			return
		}
		a.ContainerID = c.ID
		switch c.State {
		case "running":
			a.Runtime = "running"
			if c.Health == "unhealthy" {
				a.Runtime = "unhealthy"
			}
		case "paused":
			a.Runtime = "paused"
		case "exited", "created":
			a.Runtime = "stopped"
		case "removing":
			a.Runtime = "removing"
		case "restarting":
			a.Runtime = "deploying"
		default:
			a.Runtime = "failed"
		}
	}
}
