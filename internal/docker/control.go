package docker

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

// OwnedControl verifies saved ownership and performs the optional mutation inside that scope.
type OwnedControl func(context.Context, Container, string, func() error) error

type ContainerRoute struct {
	Domain    string `json:"domain"`
	Removable bool   `json:"removable"`
	ID        string `json:"id,omitempty"`
}

func (s *Service) ContainerRoutes(read func(context.Context, Container) ([]ContainerRoute, error), remove func(context.Context, Container, platform.Job, []ContainerRoute) error) {
	s.containerRoutes = read
	s.removeContainerRoutes = remove
}

func (s *Service) OwnedControls(app, compose OwnedControl) {
	s.appControl, s.composeControl = app, compose
}

func (c Container) WorkloadIdentity() WorkloadIdentity {
	return WorkloadIdentity{AppID: c.appID, DeploymentID: c.deploymentID, ContainerID: c.ID}
}

func (c Container) compose() bool {
	return c.composeOwned || c.ComposeProject != "" || c.ComposeService != ""
}

func (c Container) adoptable() bool {
	return !c.compose() && slices.Contains([]string{"discovered", "operator-controlled", "managed", "drifted"}, c.Ownership)
}

func adoptionRevision(c Container) string {
	if c.RestartPolicy == "" {
		c.RestartPolicy = "no"
	}
	var mountSources []string
	for _, m := range c.Mounts {
		mountSources = append(mountSources, m.sourceID)
	}
	return digest([]any{c.ImageID, c.Mounts, mountSources, c.Ports, c.NetworkIDs, configRevision(c)})
}

func lifecycleAction(action string) bool {
	return slices.Contains([]string{"start", "stop", "restart", "pause", "resume"}, action)
}

func (s *Service) ownedControl(c Container) OwnedControl {
	if c.Ownership == "application" && !c.compose() {
		return s.appControl
	}
	if c.compose() && (c.Ownership == "discovered" || c.Ownership == "compose") && c.ComposeProject != "" && c.ComposeService != "" {
		return s.composeControl
	}
	return nil
}

// ErrOwnership indicates the resource failed its saved owner checks.
var ErrOwnership = errors.New("owner could not authorize the container operation")

func (s *Service) validateRuntime(ctx context.Context, c Container, action string, verify bool) error {
	if !lifecycleAction(action) {
		return errForbidden
	}
	if c.adoptable() && (c.Ownership == "managed" || c.Ownership == "operator-controlled") {
		return nil
	}
	control := s.ownedControl(c)
	if control == nil || (!verify && c.compose() && c.ProjectID == "") {
		return errForbidden
	}
	if verify {
		return control(ctx, c, action, nil)
	}
	return nil
}

func (s *Service) validateRemoval(ctx context.Context, c Container) error {
	if c.Ownership == "application" && !c.compose() && s.appControl != nil {
		if err := s.appControl(ctx, c, "remove", nil); err != nil {
			return err
		}
	} else if c.Ownership != "managed" || !c.adoptable() {
		return errForbidden
	}
	if !slices.Contains([]string{"running", "exited", "created", "dead"}, c.State) {
		return ErrConflict
	}
	return nil
}

func (s *Service) applyChange(ctx context.Context, c Container, a Change, job platform.Job) error {
	mutateDocker := func() error {
		if a.Action == "remove" && c.State == "running" {
			if err := s.lifecycle.Change(ctx, c.ID, Change{Action: "stop"}); err != nil {
				return err
			}
			fresh, err := s.current(ctx, c.ID)
			if err != nil {
				return errors.Join(ErrUnavailable, err)
			}
			if fresh.State != "exited" || fresh.Ownership != c.Ownership || fresh.Name != c.Name ||
				adoptionRevision(fresh) != adoptionRevision(c) || fresh.WorkloadIdentity() != c.WorkloadIdentity() {
				return errors.Join(ErrUnavailable, ErrConflict)
			}
		}
		err := s.lifecycle.Change(ctx, c.ID, a)
		if err != nil && a.Action == "remove" && c.State == "running" {
			return errors.Join(ErrUnavailable, err)
		}
		return err
	}
	mutate := func() error {
		if !a.RemoveRoutes {
			return mutateDocker()
		}
		routes, err := s.containerRoutes(ctx, c)
		if err != nil {
			return err
		}
		if !s.confirmed(a.RouteConfirmation, job.Actor, "remove-routes", c.ID, c.Revision, digest(routes)) {
			return ErrConflict
		}
		if err := s.removeContainerRoutes(ctx, c, job, routes); err != nil {
			return err
		}
		if err := mutateDocker(); err != nil {
			return errors.Join(ErrUnavailable, err)
		}
		return nil
	}
	if control := s.ownedControl(c); control != nil {
		return control(ctx, c, a.Action, mutate)
	}
	return mutate()
}

func (s *Service) capabilities(ctx context.Context, c Container, verify bool) map[string]string {
	out := map[string]string{"inspect": "", "logs": "", "stats": ""}
	if c.State != "running" {
		out["stats"] = "Statistics require a running container."
	}
	for _, action := range []string{"start", "stop", "restart", "pause", "resume", "remove", "update", "connect", "enable-control", "enable-management", "release-control", "refresh-baseline"} {
		var err error
		switch {
		case lifecycleAction(action) && !verify:
			err = s.validateRuntime(ctx, c, action, false)
			if err == nil && !runtimeStateAllows(action, c.State) {
				err = ErrConflict
			}
		case action == "remove":
			if verify {
				err = s.validateRemoval(ctx, c)
			} else if c.Ownership != "managed" && c.Ownership != "application" || c.compose() {
				err = errForbidden
			} else if !slices.Contains([]string{"running", "exited", "created", "dead"}, c.State) {
				err = ErrConflict
			}
		case action == "connect":
			if c.Ownership != "managed" || !c.adoptable() || s.housekeeping == nil {
				err = errForbidden
			}
		default:
			err = s.validateChange(ctx, "", c, Change{Action: action, ExpectedRevision: c.Revision})
		}
		out[action] = ""
		if err != nil {
			out[action] = safeError(err)
		}
	}
	if c.compose() {
		out["remove"] = "Use the Compose project to remove its workloads."
		out["update"] = "Update the Compose project configuration."
	}
	if c.Ownership == "application" {
		out["update"] = "Edit the application configuration and deploy its new revision."
	}
	return out
}

func runtimeStateAllows(action, state string) bool {
	switch action {
	case "start":
		return state == "created" || state == "exited"
	case "stop", "pause", "restart":
		return state == "running"
	case "resume":
		return state == "paused"
	default:
		return false
	}
}

func (s *Service) adoptionPreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	c, err := s.current(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if !c.adoptable() {
		problem(w, r, errForbidden)
		return
	}
	platform.JSON(w, 200, map[string]any{
		"container": c,
		"levels": map[string][]string{
			"operator-controlled": {"start", "stop", "restart", "pause", "resume"},
			"managed":             {"start", "stop", "restart", "pause", "resume", "update", "connect", "disconnect", "remove"},
		},
	})
}

func (s *Service) adopt(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Level            string `json:"level"`
		ExpectedRevision string `json:"expectedRevision"`
	}
	if !platform.Decode(w, r, &input) {
		return
	}
	var action string
	switch input.Level {
	case "operator-controlled":
		action = "enable-control"
	case "managed":
		action = "enable-management"
	default:
		platform.Problem(w, r, 422, "invalid_management_level", "Choose lifecycle control or full management.")
		return
	}
	s.queueChange(w, r, chi.URLParam(r, "id"), Change{Action: action, ExpectedRevision: input.ExpectedRevision})
}

func (s *Service) releaseControl(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpectedRevision string `json:"expectedRevision"`
	}
	if platform.Decode(w, r, &input) {
		s.queueChange(w, r, chi.URLParam(r, "id"), Change{Action: "release-control", ExpectedRevision: input.ExpectedRevision})
	}
}

func (s *Service) RegisterApplicationActions(r chi.Router) {
	r.Post("/apps/{appId}/actions", s.applicationAction)
	r.Post("/apps/{appId}/remove", s.applicationRemove)
	r.Post("/apps/{appId}/remove-preview", s.removePreview)
}

func (s *Service) applicationAction(w http.ResponseWriter, r *http.Request) {
	var a Change
	if !platform.Decode(w, r, &a) {
		return
	}
	if !lifecycleAction(a.Action) {
		problem(w, r, errForbidden)
		return
	}
	s.queueChange(w, r, chi.URLParam(r, "appId"), a)
}

func (s *Service) applicationRemove(w http.ResponseWriter, r *http.Request) {
	var a Change
	if !platform.Decode(w, r, &a) {
		return
	}
	if a.Action != "remove" {
		problem(w, r, errForbidden)
		return
	}
	s.queueChange(w, r, chi.URLParam(r, "appId"), a)
}

func (s *Service) actionContainer(ctx context.Context, id, appID string) (Container, error) {
	if appID != "" {
		err := s.db.QueryRowContext(ctx, `SELECT d.container_id FROM apps a JOIN deployments d ON a.active_deployment=d.id
   WHERE a.id=? AND d.app_id=a.id AND d.state='active'`, appID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return Container{}, ErrMissing
		}
		if err != nil {
			return Container{}, errState
		}
	}
	c, err := s.current(ctx, id)
	if err == nil && appID != "" && (c.appID != appID || c.Ownership != "application") {
		return Container{}, ErrConflict
	}
	return c, err
}
