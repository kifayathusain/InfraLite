package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type provisionEngine interface {
	PostgresImage(context.Context, string) (string, error)
	PostgresResources(context.Context, string) (string, string, error)
	NewPostgresWorkload(context.Context, string, string, string, string, []byte) (docker.WorkloadIdentity, error)
	ChangeWorkload(context.Context, docker.WorkloadIdentity, string) error
	PostgresAddress(context.Context, docker.WorkloadIdentity, string) (string, error)
}

type provisionRequest struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

var pinnedImage = regexp.MustCompile(`^docker\.io/library/postgres@sha256:[a-f0-9]{64}$`)

func (s *Service) provision(w http.ResponseWriter, r *http.Request) {
	if s.provisioner == nil {
		replyError(w, r, errUnavailable)
		return
	}
	var in provisionRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	if !namePattern.MatchString(in.Name) || !pinnedImage.MatchString(in.Image) {
		replyError(w, r, errInvalid)
		return
	}
	platform.Queue(w, r, s.jobs, "postgres.provision", "postgres-name:"+in.Name, in)
}

func (s *Service) Execute(ctx context.Context, job platform.Job) platform.JobResult {
	ctx, done := context.WithTimeout(ctx, 2*time.Minute)
	defer done()
	switch job.Operation {
	case "postgres.provision":
		var in provisionRequest
		if json.Unmarshal(job.Payload, &in) != nil || !namePattern.MatchString(in.Name) || !pinnedImage.MatchString(in.Image) || s.provisioner == nil {
			return jobResult("failed", "Check the instance name and pinned local PostgreSQL image.")
		}
		return s.provisionInstance(ctx, job, in)
	case "postgres.database-create", "postgres.database-owner", "postgres.database-drop":
		return s.executeDatabase(ctx, job)
	case "postgres.role":
		return s.executeRole(ctx, job)
	case "postgres.grant":
		return s.executeGrant(ctx, job)
	default:
		return jobResult("failed", "Unknown PostgreSQL operation.")
	}
}

func jobResult(state, message string) platform.JobResult {
	return platform.JobResult{State: state, Message: message}
}

func (s *Service) provisionInstance(ctx context.Context, job platform.Job, in provisionRequest) platform.JobResult {
	var existing string
	err := s.db.QueryRowContext(ctx, "SELECT id FROM postgres_instances WHERE name=?", in.Name).Scan(&existing)
	if !errors.Is(err, sql.ErrNoRows) {
		return jobResult("failed", "The instance name is already in use or could not be checked.")
	}
	image, err := s.provisioner.PostgresImage(ctx, in.Image)
	if err != nil {
		return jobResult("failed", "Preload the pinned official PostgreSQL 18 image with the supported PGDATA layout.")
	}
	password := []byte(platform.RandomToken())
	defer clear(password)
	sealed, err := s.secrets.Seal(instancePurpose(job.ID), password)
	if err != nil {
		return jobResult("failed", "Configure the InfraLite master key before provisioning.")
	}
	if err = s.recordProvision(ctx, job.ID, in, sealed); err != nil {
		return jobResult("failed", "The provisioning request could not be persisted.")
	}
	fail := func(message string) platform.JobResult {
		record, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		_, _ = s.db.ExecContext(record, "UPDATE postgres_provisioning SET state='needs_review' WHERE job_id=?", job.ID)
		return jobResult("needs_review", message+" Any created volume was retained.")
	}
	s.jobs.Progress(ctx, job.ID, "Creating a private bridge and fresh PostgreSQL volume.")
	network, volume, resourceErr := s.provisioner.PostgresResources(ctx, job.ID)
	if _, err = s.db.ExecContext(ctx, "UPDATE postgres_provisioning SET network_id=?,volume_name=? WHERE job_id=?", network, volume, job.ID); err != nil || resourceErr != nil {
		return fail("Could not confirm fresh provisioning resources. Existing data was left in place.")
	}
	target, createErr := s.provisioner.NewPostgresWorkload(ctx, job.ID, image, network, volume, password)
	if _, err = s.db.ExecContext(ctx, "UPDATE postgres_provisioning SET container_id=? WHERE job_id=?", target.ContainerID, job.ID); err != nil || createErr != nil {
		return fail("Could not initialize the PostgreSQL workload.")
	}
	if err = s.provisioner.ChangeWorkload(ctx, target, "start"); err != nil {
		return fail("Could not start the PostgreSQL workload.")
	}
	s.jobs.Progress(ctx, job.ID, "Waiting for private PostgreSQL readiness.")
	endpoint := Endpoint{Port: 5432, User: "postgres", Maintenance: "postgres", TLS: "disable"}
	wait, stop := context.WithTimeout(ctx, 55*time.Second)
	defer stop()
	var identity string
	for {
		host, err := s.provisioner.PostgresAddress(wait, target, network)
		if err == nil && privateHost(host) {
			endpoint.Host = host
			conn, err := endpoint.connect(wait, string(password), "")
			if err == nil {
				identity = ""
				var version int
				var data string
				err = conn.QueryRow(wait, "SELECT current_setting('server_version_num')::int,current_setting('data_directory'),system_identifier::text FROM pg_control_system() WHERE NOT pg_is_in_recovery()").Scan(&version, &data, &identity)
				closeConnection(conn)
				if err != nil || version < 180000 || version >= 190000 || data != "/var/lib/postgresql/18/docker" || identity == "" {
					return fail("The running workload did not confirm PostgreSQL 18 and the supported data directory.")
				}
				break
			}
		}
		select {
		case <-wait.Done():
			return fail("PostgreSQL did not become ready on its private network.")
		case <-time.After(400 * time.Millisecond):
		}
	}
	i := Instance{ID: job.ID, Name: in.Name, Endpoint: endpoint, ContainerID: target.ContainerID,
		PrivateName: "infralite-pg-" + job.ID[:16], identity: identity, secret: sealed.ID, CreatedAt: time.Now().UTC()}
	if err = s.finishProvision(ctx, i, job.Actor); err != nil {
		return fail("PostgreSQL started but registration could not be committed.")
	}
	return jobResult("succeeded", "PostgreSQL is ready on its private network.")
}

func (s *Service) recordProvision(ctx context.Context, id string, in provisionRequest, secret platform.EncryptedSecret) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = secret.Insert(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO postgres_provisioning(job_id,name,image,secret_id,state) VALUES(?,?,?,?,'starting')", id, in.Name, in.Image, secret.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) finishProvision(ctx context.Context, i Instance, actor string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO postgres_instances("+instanceColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		i.ID, i.Name, i.Host, i.Port, i.Maintenance, i.User, i.TLS, i.ContainerID, i.identity, i.secret, i.CreatedAt.Unix(), i.PrivateName); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE postgres_provisioning SET state='ready' WHERE job_id=?", i.ID); err != nil {
		return err
	}
	if err = platform.Audit(ctx, tx, actor, "postgres.register", i.ID, "succeeded", "", i.CreatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) Observe(ctx context.Context, job platform.Job) string {
	if !strings.HasPrefix(job.Operation, "postgres.") {
		return ""
	}
	var state string
	if s.db.QueryRowContext(ctx, "SELECT state FROM postgres_provisioning WHERE job_id=?", job.ID).Scan(&state) == nil {
		if state == "ready" {
			return "The PostgreSQL instance is registered."
		}
		return "Provisioning records and any created volume were retained."
	}
	return "Check the PostgreSQL resource before retrying."
}
