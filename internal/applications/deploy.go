package applications

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

func failure(err error) platform.JobResult {
	_, _, message := details(err)
	return platform.JobResult{State: "failed", Message: message}
}
func result(state, message string) platform.JobResult {
	return platform.JobResult{State: state, Message: message}
}
func identity(d Deployment) docker.WorkloadIdentity {
	return docker.WorkloadIdentity{AppID: d.AppID, DeploymentID: d.ID, ContainerID: d.ContainerID}
}
func (s *Service) Execute(parent context.Context, job platform.Job) platform.JobResult {
	ctx, cancel := context.WithTimeout(parent, 12*time.Minute)
	defer cancel()
	if job.Operation == "app.delete" {
		return s.executeDelete(ctx, job)
	}
	var in deployInput
	if json.Unmarshal(job.Payload, &in) != nil || in.Revision < 1 {
		return failure(errInvalid)
	}
	a, err := s.app(ctx, strings.TrimPrefix(job.Target, "app:"))
	if err != nil {
		return failure(err)
	}
	plan, err := s.release(ctx, a, in)
	if err != nil {
		return failure(err)
	}
	if plan.Downtime && !in.ConfirmDowntime {
		return result("failed", "Confirm the stop/start plan before replacing this workload.")
	}
	env, mounts, err := s.workloadSettings(ctx, a, plan.Config, true)
	if err != nil {
		return failure(err)
	}
	previous := plan.previous
	publishes := plan.Config.Domains != nil || previous.Config.Domains != nil
	if publishes && (s.proxy == nil || plan.Strategy == "stop-start" && previous.Config.Domains != nil) {
		return result("failed", "A routed upgrade requires a candidate that can run beside the active workload. Use an internal network endpoint and avoid writable mounts for this cutover.")
	}
	var publication Publication
	s.jobs.Progress(ctx, job.ID, "Preparing the resolved image.")
	imageID, err := s.images.Materialize(ctx, plan.Config.imageRequest(), plan.Image)
	if err != nil {
		return failure(err)
	}
	config := plan.Config
	config.ImageDigest = plan.Image.Digest
	revision := a.Revision
	if in.Mode == "rollback" || in.Mode == "redeploy" && len(configDiff(a.Config, config)) > 0 {
		revision++
	}
	d := Deployment{ID: platform.RandomToken(), AppID: a.ID, JobID: job.ID, Config: config, Revision: revision, ImageID: imageID, Digest: plan.Image.Digest, CreatedAt: time.Now().UTC()}
	raw, _ := json.Marshal(d.Config)
	_, err = s.db.ExecContext(ctx, "INSERT INTO deployments(id,app_id,job_id,config,revision,registry_id,image_id,digest,state,created_at) VALUES(?,?,?,?,?,NULLIF(?,''),?,?,'creating',?)", d.ID, a.ID, job.ID, raw, d.Revision, config.RegistryID, imageID, d.Digest, d.CreatedAt.Unix())
	if err != nil {
		return failure(err)
	}
	touchedOld := false
	restoreOld := func(recover context.Context) error {
		if !touchedOld {
			return nil
		}
		prior := identity(previous)
		old, err := s.engine.Workload(recover, prior)
		if err != nil {
			return err
		}
		if !old.Running {
			_, priorMounts, err := s.workloadSettings(recover, a, previous.Config, false)
			if err != nil {
				return err
			}
			if err = s.writerAvailable(recover, priorMounts); err != nil {
				return err
			}
			if err = s.engine.ChangeWorkload(recover, prior, "start"); err != nil {
				return err
			}
		}
		if err = s.engine.SetWorkloadRestart(recover, prior, previous.Config.Restart); err != nil {
			return err
		}
		return s.ready(recover, previous)
	}
	fail := func(message string, uncertain bool) platform.JobResult {
		recover, release := context.WithTimeout(context.Background(), 70*time.Second)
		defer release()
		if publication.Revision != "" {
			if restoreOld(recover) != nil || s.proxy.UndoPublication(recover, publication.Revision) != nil {
				return result("needs_review", message+" Caddy may still serve the candidate. Its identity was retained.")
			}
			touchedOld = false
		}
		outcome := s.failDeployment(d, message, uncertain)
		if touchedOld {
			if restoreOld(recover) != nil {
				return result("needs_review", outcome.Message+" The previous workload could not be verified after restart.")
			}
			outcome.Message += " The previous workload is ready."
		}
		return outcome
	}
	stopPrevious := func() error {
		if previous.ID == "" {
			return nil
		}
		touchedOld = true
		prior := identity(previous)
		if err := s.engine.SetWorkloadRestart(ctx, prior, "no"); err != nil {
			return err
		}
		return s.engine.ChangeWorkload(ctx, prior, "stop")
	}
	if plan.Strategy == "stop-start" {
		s.jobs.Progress(ctx, job.ID, "Stopping the previous workload before using its port or storage.")
		if err = stopPrevious(); err != nil {
			return fail("Docker did not confirm stopping the previous workload.", true)
		}
	}
	if err = s.writerAvailable(ctx, mounts); err != nil {
		return fail("A workload already holds a writable volume, or volume use could not be checked.", false)
	}
	c := d.Config
	name := "infralite-" + a.Name + "-" + d.ID[:12]
	alias := a.Name + "-" + a.ID[:8]
	initialAlias := alias
	if plan.Strategy == "candidate" {
		initialAlias = name
	}
	w := docker.Workload{AppID: a.ID, DeploymentID: d.ID, Alias: initialAlias, Name: name, ImageID: d.ImageID, NetworkID: c.NetworkID, InternalPort: c.Port, HostPort: c.HostPort, RestartPolicy: "no", MemoryBytes: c.Memory, NanoCPUs: c.CPUs, Environment: env, Mounts: mounts}
	if h := c.DockerHealth; h != nil {
		w.HealthPath, w.HealthTimeout = h.Path, h.Timeout
	}
	d.ContainerID, err = s.engine.CreateWorkload(ctx, w)
	if err != nil {
		return fail("Docker did not confirm container creation.", errors.Is(err, docker.ErrUnavailable))
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE deployments SET container_id=?,state='starting' WHERE id=?", d.ContainerID, d.ID); err != nil {
		return fail("Could not save the new container identity.", false)
	}
	if err = s.engine.ChangeWorkload(ctx, identity(d), "start"); err != nil {
		return fail("Docker did not start the workload.", false)
	}
	s.jobs.Progress(ctx, job.ID, "Checking candidate readiness.")
	if err = s.ready(ctx, d); err != nil {
		return fail("The workload did not pass its readiness check.", false)
	}
	if publishes {
		s.jobs.Progress(ctx, job.ID, "Verifying the application endpoint through Caddy.")
		publication, err = s.proxy.Publish(ctx, job.ID, job.Actor, PublishRequest{
			AppID: a.ID, ContainerID: d.ContainerID, NetworkID: c.NetworkID, Port: c.Port, HealthPath: c.Health.Path, Domains: c.Domains,
		})
		if err != nil {
			if publication.NeedsReview {
				return result("needs_review", "Caddy recovery needs review. The active workload and candidate were retained.")
			}
			return fail("Caddy did not confirm the application route. The previous site remains selected.", false)
		}
		d.ProxyRevision, d.DNSStatus, d.CertificateStatus = publication.Revision, publication.DNS, publication.Certificate
	}
	if plan.Strategy == "candidate" {
		s.jobs.Progress(ctx, job.ID, "Switching the application endpoint.")
		if err = stopPrevious(); err != nil {
			return fail("Docker did not confirm stopping the previous workload.", true)
		}
		if c.Domains == nil {
			if err = s.engine.SetWorkloadAlias(ctx, identity(d), c.NetworkID, alias); err != nil {
				return fail("Docker did not switch the application network alias.", false)
			}
			if err = s.ready(ctx, d); err != nil {
				return fail("The new endpoint did not pass readiness after the switch.", false)
			}

		}
	}
	if err = s.activate(ctx, a, d); err != nil {
		return fail("The application changed before activation.", false)
	}
	if err = s.engine.SetWorkloadRestart(ctx, identity(d), c.Restart); err != nil {
		return result("needs_review", "Deployment is active. Docker did not confirm the configured restart policy.")
	}
	return result("succeeded", "Deployment is ready.")
}
func (s *Service) ready(ctx context.Context, d Deployment) error {
	c := d.Config
	if c.Health.Path == "" {
		v, err := s.engine.Workload(ctx, identity(d))
		if err != nil {
			return err
		}
		if !v.Running || v.ImageID != d.ImageID {
			return errConflict
		}
		return nil
	}
	readiness, cancel := context.WithTimeout(ctx, time.Duration(c.Health.Timeout)*time.Second)
	defer cancel()
	for {
		if err := s.engine.ProbeWorkload(readiness, identity(d), c.NetworkID, c.Port, c.Health.Path); err == nil {
			return nil
		}
		select {
		case <-readiness.Done():
			return readiness.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
func (s *Service) activate(ctx context.Context, a App, d Deployment) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	raw, _ := json.Marshal(d.Config)
	update, err := tx.ExecContext(ctx, "UPDATE apps SET active_deployment=?,revision=?,config=?,registry_id=NULLIF(?, '') WHERE id=? AND revision=? AND COALESCE(active_deployment,'')=?", d.ID, d.Revision, raw, d.Config.RegistryID, a.ID, a.Revision, a.Active)
	if err != nil {
		return err
	}
	count, err := update.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errConflict
	}
	if a.Active != "" {
		if _, err = tx.ExecContext(ctx, "UPDATE deployments SET state='retired' WHERE id=? AND app_id=?", a.Active, a.ID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE deployments SET state='active',proxy_revision=?,dns_status=?,certificate_status=? WHERE id=?", d.ProxyRevision, d.DNSStatus, d.CertificateStatus, d.ID); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Service) failDeployment(d Deployment, message string, uncertain bool) platform.JobResult {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	state := "failed"
	if d.ContainerID != "" {
		id := identity(d)
		err := s.engine.ChangeWorkload(ctx, id, "stop")
		if err == nil {
			err = s.engine.ChangeWorkload(ctx, id, "remove")
		}
		if err != nil && !errors.Is(err, docker.ErrMissing) {
			uncertain = true
		}
	}
	if uncertain {
		state = "needs_review"
		message += " Inspect the labeled deployment before retrying."
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE deployments SET state=?,container_id=? WHERE id=?", state, d.ContainerID, d.ID); err != nil {
		return result("needs_review", message+" The final state could not be saved.")
	}
	return result(state, message)
}
