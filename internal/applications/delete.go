package applications

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type deleteInput struct {
	Revision     int    `json:"expectedRevision"`
	ConfirmName  string `json:"confirmName"`
	Evidence     string `json:"evidence"`
	RemoveRoutes bool   `json:"removeRoutes,omitempty"`
}
type deletePlan struct {
	Name       string             `json:"name"`
	Revision   int                `json:"expectedRevision"`
	Containers []docker.Container `json:"containers"`
	Routes     []string           `json:"routes"`
	Evidence   string             `json:"evidence"`
	identities []docker.WorkloadIdentity
}

func (s *Service) deletionPlan(ctx context.Context, id string) (deletePlan, error) {
	a, err := s.app(ctx, id)
	plan := deletePlan{Name: a.Name, Revision: a.Revision, Containers: []docker.Container{}, Routes: []string{}}
	if err != nil {
		return plan, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+deploymentColumns+" FROM deployments WHERE app_id=? ORDER BY id", id)
	if err != nil {
		return plan, err
	}
	deployments := map[string]Deployment{}
	for rows.Next() {
		d, err := readDeployment(rows)
		if err != nil {
			rows.Close()
			return plan, err
		}
		deployments[d.ID] = d
		if d.Config.Domains != nil && !slices.Contains(plan.Routes, d.Config.Domains.Domain) {
			plan.Routes = append(plan.Routes, d.Config.Domains.Domain)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return plan, err
	}
	if len(deployments) > 0 {
		containers, err := s.engine.Containers(ctx)
		if err != nil {
			return plan, err
		}
		slices.SortFunc(containers, func(a, b docker.Container) int { return strings.Compare(a.ID, b.ID) })
		for _, c := range containers {
			identity := c.WorkloadIdentity()
			if identity.AppID != a.ID {
				continue
			}
			d, ok := deployments[identity.DeploymentID]
			if !ok || identity.ContainerID != d.ContainerID || c.ImageID != d.ImageID || c.Ownership != "application" || c.ComposeProject != "" ||
				!slices.Contains([]string{"running", "exited", "created", "dead"}, c.State) {
				return plan, errConflict
			}
			plan.Containers = append(plan.Containers, c)
			plan.identities = append(plan.identities, identity)
		}
	}
	slices.Sort(plan.Routes)
	var runtime []any
	for _, c := range plan.Containers {
		ports := append([]string{}, c.Ports...)
		slices.Sort(ports)
		runtime = append(runtime, []any{c.ID, c.Name, c.ImageID, c.State, c.Ownership, c.Mounts, c.NetworkIDs, ports})
	}
	evidence, _ := json.Marshal([]any{id, a.Revision, a.Active, plan.Routes, runtime})
	sum := sha256.Sum256(evidence)
	plan.Evidence = hex.EncodeToString(sum[:])
	return plan, nil
}

func (s *Service) deletePreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	plan, err := s.deletionPlan(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, plan)
}

func (s *Service) deleteApp(w http.ResponseWriter, r *http.Request) {
	var in deleteInput
	if !platform.Decode(w, r, &in) {
		return
	}
	if in.Revision < 1 || len(in.Evidence) != 64 || !validName.MatchString(in.ConfirmName) {
		problem(w, r, errInvalid)
		return
	}
	platform.Queue(w, r, s.jobs, "app.delete", "app:"+chi.URLParam(r, "id"), in)
}

func (s *Service) executeDelete(ctx context.Context, job platform.Job) platform.JobResult {
	var in deleteInput
	if json.Unmarshal(job.Payload, &in) != nil {
		return failure(errInvalid)
	}
	id := strings.TrimPrefix(job.Target, "app:")
	plan, err := s.deletionPlan(ctx, id)
	if err != nil {
		return failure(err)
	}
	if in.Revision != plan.Revision || in.Evidence != plan.Evidence || in.ConfirmName != plan.Name {
		return failure(errConflict)
	}
	if len(plan.Routes) > 0 {
		if !in.RemoveRoutes || s.proxy == nil {
			return result("failed", "Review and explicitly remove the application’s managed Caddy routes before deleting the application.")
		}
		if _, err = s.proxy.Publish(ctx, job.ID, job.Actor, PublishRequest{AppID: id}); err != nil {
			return result("needs_review", "Check Caddy before retrying application deletion.")
		}
	}
	for _, identity := range plan.identities {
		if err = s.engine.ChangeWorkload(ctx, identity, "stop"); err == nil {
			err = s.engine.ChangeWorkload(ctx, identity, "remove")
		}
		if err != nil && !errors.Is(err, docker.ErrMissing) {
			return result("needs_review", "Check the remaining deployment containers and request a new deletion preview.")
		}
	}
	if err := s.deleteRecords(ctx, id, plan.Revision); err != nil {
		return result("needs_review", "Docker removal finished. Refresh the deletion preview to retry cleaning up application records.")
	}
	return result("succeeded", "Application removed. Volumes, bind-mounted files and images were preserved.")
}

func (s *Service) deleteRecords(ctx context.Context, id string, revision int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT secret_id FROM app_secrets WHERE app_id=?", id)
	if err != nil {
		return err
	}
	var secretIDs []string
	for rows.Next() {
		var secretID string
		if err = rows.Scan(&secretID); err != nil {
			rows.Close()
			return err
		}
		secretIDs = append(secretIDs, secretID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM app_secrets WHERE app_id=?", id); err != nil {
		return err
	}
	for _, secretID := range secretIDs {
		if _, err = tx.ExecContext(ctx, `DELETE FROM secrets WHERE id=? AND NOT EXISTS(SELECT 1 FROM app_secrets WHERE secret_id=?)`, secretID, secretID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM deployments WHERE app_id=?", id); err != nil {
		return err
	}
	update, err := tx.ExecContext(ctx, "DELETE FROM apps WHERE id=? AND revision=?", id, revision)
	if err != nil {
		return err
	}
	if n, err := update.RowsAffected(); err != nil || n != 1 {
		return errConflict
	}
	return tx.Commit()
}
