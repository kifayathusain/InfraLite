package docker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

const volumeIdentity = "io.infralite.volume-id"
const imageCleanup = "io.infralite.cleanup-eligible"

var imageID = regexp.MustCompile("^sha256:[a-f0-9]{64}$")
var volumeName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,95}$")

type Housekeeping interface {
	Image(context.Context, string) (Item, error)
	Volume(context.Context, string) (Item, error)
	Network(context.Context, string) (Item, error)
	Pull(context.Context, string) (string, error)
	CreateVolume(context.Context, string, string) error
	RemoveImage(context.Context, string) error
	RemoveVolume(context.Context, string, string) error
	DiskUsage(context.Context, string) (Usage, error)
}
type Usage struct {
	BuildCacheBytes       int64  `json:"buildCacheBytes"`
	ReclaimableCacheBytes int64  `json:"reclaimableCacheBytes"`
	VolumeBytes           *int64 `json:"volumeBytes,omitempty"`
}
type Dependent struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}
type ResourceView struct {
	Item
	Dependencies []Dependent `json:"dependencies"`
}
type CleanupTarget struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}
type CleanupPreview struct {
	ResourceView
	Kind                   string `json:"kind"`
	BlockedReason          string `json:"blockedReason,omitempty"`
	ReclaimUpperBoundBytes *int64 `json:"reclaimUpperBoundBytes"`
	Confirmation           string `json:"confirmation,omitempty"`
	Loss                   string `json:"loss"`
}
type CleanupApply struct {
	CleanupTarget
	Confirmation  string `json:"confirmation"`
	ConfirmVolume string `json:"confirmVolume,omitempty"`
}
type PullInput struct {
	Reference string `json:"reference"`
}
type VolumeInput struct {
	Name string `json:"name"`
}

func (s *Service) EnableHousekeeping(backend Housekeeping) { s.housekeeping = backend }

func (s *Service) ScheduleImageCleanup(id string) error {
	if s.mode != "local" || !imageID.MatchString(id) {
		return errors.New("scheduled cleanup requires a local immutable image ID")
	}
	s.cleanupImage = id
	return nil
}
func (s *Service) registerHousekeeping(r chi.Router) {
	for _, kind := range []string{"images", "volumes", "networks"} {
		r.Get("/"+kind+"/{id}", func(w http.ResponseWriter, r *http.Request) { s.resourceDetail(w, r, kind) })
	}
	r.Post("/images/pull", s.pull)
	r.Post("/volumes", s.createVolume)
	r.Post("/cleanup/preview", s.cleanupPreview)
	r.Post("/cleanup/apply", s.cleanupApply)
	r.Get("/cleanup/usage", s.usage)
}
func validID(kind, id string) bool {
	switch kind {
	case "images":
		return imageID.MatchString(id)
	case "volumes":
		return volumeName.MatchString(id)
	case "networks":
		return containerID.MatchString(id)
	}
	return false
}
func (s *Service) resource(ctx context.Context, kind, id string) (ResourceView, error) {
	var item Item
	var err error
	if !validID(kind, id) {
		return ResourceView{}, ErrMissing
	}
	switch kind {
	case "images":
		item, err = s.housekeeping.Image(ctx, id)
	case "networks":
		item, err = s.housekeeping.Network(ctx, id)
	case "volumes":
		item, err = s.housekeeping.Volume(ctx, id)
	}
	if err != nil {
		return ResourceView{}, err
	}
	if item.ID != id {
		return ResourceView{}, ErrMissing
	}
	containers, err := s.inventory.Containers(ctx)
	if err != nil {
		return ResourceView{}, err
	}
	view := ResourceView{Item: item, Dependencies: []Dependent{}}
	for _, c := range containers {
		var uses bool
		switch kind {
		case "images":
			uses = c.ImageID == id || c.Image == id
		case "networks":
			uses = slices.Contains(c.NetworkIDs, id)
		case "volumes":
			uses = slices.ContainsFunc(c.Mounts, func(m Mount) bool { return m.Type == "volume" && m.Name == id })
		}
		if uses {
			view.Dependencies = append(view.Dependencies, Dependent{ID: c.ID, Name: c.Name, State: c.State})
		}
	}
	return view, nil
}
func (s *Service) resourceDetail(w http.ResponseWriter, r *http.Request, kind string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result, err := s.resource(ctx, kind, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, result)
}
func (s *Service) validateNetworkChange(ctx context.Context, c Container, a Change) error {
	if !c.CanManage || c.ComposeProject != "" {
		return errForbidden
	}
	network, err := s.housekeeping.Network(ctx, a.NetworkID)
	if err != nil {
		return err
	}
	if network.ID != a.NetworkID || network.Driver != "bridge" || network.Scope != "local" || network.Name == "bridge" {
		return errForbidden
	}
	attached := slices.Contains(c.NetworkIDs, network.ID)
	if (a.Action == "connect") == attached {
		return ErrConflict
	}
	return nil
}
func normalizedPublic(value string) (string, error) {
	if len(value) > 255 || strings.TrimSpace(value) != value {
		return "", ErrConflict
	}
	named, err := reference.ParseNormalizedNamed(value)
	if err != nil {
		return "", err
	}
	domain := reference.Domain(named)
	if domain != "docker.io" && domain != "ghcr.io" {
		return "", ErrConflict
	}
	return reference.TagNameOnly(named).String(), nil
}
func (s *Service) pull(w http.ResponseWriter, r *http.Request) {
	var input PullInput
	if !platform.Decode(w, r, &input) {
		return
	}
	value, err := normalizedPublic(input.Reference)
	if err != nil {
		platform.Problem(w, r, 422, "invalid_image", "Enter a public Docker Hub or GHCR image tag or digest.")
		return
	}
	input.Reference = value
	s.submit(w, r, "image.pull", value, input)
}
func (s *Service) createVolume(w http.ResponseWriter, r *http.Request) {
	var input VolumeInput
	if !platform.Decode(w, r, &input) {
		return
	}
	if !volumeName.MatchString(input.Name) {
		platform.Problem(w, r, 422, "invalid_volume", "Enter a volume name of 2–96 letters, digits, dots, dashes or underscores.")
		return
	}
	s.submit(w, r, "volume.create", "volumes:"+input.Name, input)
}
func (s *Service) cleanupState(ctx context.Context, target CleanupTarget) (CleanupPreview, error) {
	view, err := s.resource(ctx, target.Kind, target.ID)
	result := CleanupPreview{ResourceView: view, Kind: target.Kind}
	if err != nil {
		return result, err
	}
	if len(view.Dependencies) > 0 {
		result.BlockedReason = "One or more containers still reference this resource."
	}
	switch target.Kind {
	case "images":
		result.Loss = "The local image and its unshared layers may be deleted."
		var covered int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM protected_images WHERE id=?", view.ID).Scan(&covered); err != nil {
			return result, errState
		}
		if covered > 0 || !view.eligible || len(view.Tags) > 0 || len(view.Digests) > 0 {
			if result.BlockedReason == "" {
				result.BlockedReason = "Only explicitly cleanup-eligible dangling images without protected references can be removed."
			}
		}
		if result.BlockedReason == "" && view.SizeBytes >= 0 {
			result.ReclaimUpperBoundBytes = &view.SizeBytes
		}
	case "volumes":
		result.Loss = "Deleting this named volume permanently deletes all its data."
		var identity string
		err := s.db.QueryRowContext(ctx, "SELECT identity FROM managed_volumes WHERE name=?", view.ID).Scan(&identity)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return result, errState
		}
		if view.Driver != "local" || identity == "" || view.identity != identity {
			if result.BlockedReason == "" {
				result.BlockedReason = "Only volumes created by this InfraLite instance can be removed."
			}
		}
	}
	return result, nil
}
func cleanupRevision(p CleanupPreview) string {
	return digest([]any{p.ID, p.Created, p.Driver, p.identity, p.eligible, p.Tags, p.Digests})
}
func (s *Service) cleanupPreview(w http.ResponseWriter, r *http.Request) {
	var target CleanupTarget
	if !platform.Decode(w, r, &target) {
		return
	}
	if target.Kind != "images" && target.Kind != "volumes" {
		platform.Problem(w, r, 422, "invalid_cleanup", "Choose an image or named volume.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	result, err := s.cleanupState(ctx, target)
	if err != nil {
		problem(w, r, err)
		return
	}
	if result.BlockedReason == "" {
		if result.Kind == "volumes" {
			usage, err := s.housekeeping.DiskUsage(ctx, result.ID)
			if err == nil {
				result.ReclaimUpperBoundBytes = usage.VolumeBytes
			}
		}
		result.Confirmation = s.confirmation(platform.Actor(ctx), "cleanup", result.Kind, result.ID, cleanupRevision(result))
	}
	platform.JSON(w, 200, result)
}
func (s *Service) validCleanup(ctx context.Context, actor string, input CleanupApply) (CleanupPreview, error) {
	result, err := s.cleanupState(ctx, input.CleanupTarget)
	if err != nil {
		return result, err
	}
	if result.BlockedReason != "" || !s.confirmed(input.Confirmation, actor, "cleanup", result.Kind, result.ID, cleanupRevision(result)) {
		return result, ErrConflict
	}
	if result.Kind == "volumes" && input.ConfirmVolume != result.Name {
		return result, errForbidden
	}
	return result, nil
}
func (s *Service) cleanupApply(w http.ResponseWriter, r *http.Request) {
	var input CleanupApply
	if !platform.Decode(w, r, &input) {
		return
	}
	if (input.Kind != "images" && input.Kind != "volumes") || len(input.Confirmation) > 128 || len(input.ConfirmVolume) > 96 {
		platform.Problem(w, r, 422, "invalid_cleanup", "Choose an image or named volume and supply its confirmation.")
		return
	}
	key := input.Kind + ":" + input.ID
	if s.replay(w, r, "cleanup.apply", key, input) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.validCleanup(ctx, platform.Actor(ctx), input); err != nil {
		problem(w, r, err)
		return
	}
	s.submit(w, r, "cleanup.apply", key, input)
}
func (s *Service) usage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	result, err := s.housekeeping.DiskUsage(ctx, "")
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, result)
}
func (s *Service) executeHousekeeping(parent context.Context, job platform.Job) platform.JobResult {
	timeout := 45 * time.Second
	if job.Operation == "image.pull" {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	switch job.Operation {
	case "image.pull":
		var input PullInput
		if json.Unmarshal(job.Payload, &input) != nil {
			return failed("Invalid pull request.")
		}
		ref, err := normalizedPublic(input.Reference)
		if err != nil || ref != job.Target {
			return failed("Invalid public image reference.")
		}
		id, err := s.housekeeping.Pull(ctx, ref)
		if err != nil {
			if errors.Is(err, ErrConflict) || errors.Is(err, ErrMissing) {
				return failed("The registry did not provide this public image.")
			}
			return review("Docker did not confirm the pull. Inspect local images before retrying.")
		}
		if !imageID.MatchString(id) {
			return review("Docker reported an unexpected image ID.")
		}
		if _, err = s.db.ExecContext(ctx, "INSERT OR IGNORE INTO protected_images VALUES (?)", id); err != nil {
			return review("Image pulled. Its protection record could not be saved.")
		}
		return succeeded("Image pulled and protected from cleanup.")
	case "volume.create":
		var input VolumeInput
		if json.Unmarshal(job.Payload, &input) != nil || !volumeName.MatchString(input.Name) || "volumes:"+input.Name != job.Target {
			return failed("Invalid volume name.")
		}
		if _, err := s.housekeeping.Volume(ctx, input.Name); !errors.Is(err, ErrMissing) {
			if err == nil {
				return failed("A volume with that name already exists.")
			}
			return failed(safeError(err))
		}
		identity := digest(job.ID)
		if err := s.housekeeping.CreateVolume(ctx, input.Name, identity); err != nil {
			if errors.Is(err, ErrConflict) {
				return failed("The volume name was claimed by another resource.")
			}
			return review("Docker did not confirm the volume creation. Inspect the volume before retrying.")
		}
		if _, err := s.db.ExecContext(ctx, "INSERT INTO managed_volumes VALUES (?,?) ON CONFLICT(name) DO UPDATE SET identity=excluded.identity", input.Name, identity); err != nil {
			return review("Volume created. Its ownership record could not be saved.")
		}
		return succeeded("Named volume created.")
	case "cleanup.scheduled-image":
		if s.mode != "local" || s.cleanupImage == "" || job.Target != "images:"+s.cleanupImage {
			return failed("Scheduled image cleanup is disabled for this target.")
		}
		p, err := s.cleanupState(ctx, CleanupTarget{Kind: "images", ID: s.cleanupImage})
		if errors.Is(err, ErrMissing) {
			return succeeded("Scheduled image is already absent.")
		}
		if err != nil {
			return failed(safeError(err))
		}
		if p.ID != s.cleanupImage || p.BlockedReason != "" {
			return failed("Scheduled image is protected, referenced, or ineligible for cleanup.")
		}
		return s.removeCleanupImage(ctx, p.ID)
	case "cleanup.apply":
		var input CleanupApply
		if json.Unmarshal(job.Payload, &input) != nil || input.Kind+":"+input.ID != job.Target || (input.Kind != "images" && input.Kind != "volumes") {
			return failed("Invalid cleanup request.")
		}
		result, err := s.validCleanup(ctx, job.Actor, input)
		if err != nil {
			return failed(safeError(err))
		}
		if input.Kind == "images" {
			return s.removeCleanupImage(ctx, result.ID)
		}
		err = s.housekeeping.RemoveVolume(ctx, result.ID, result.identity)
		if err != nil {
			if errors.Is(err, ErrUnavailable) {
				return review("Docker did not confirm removal. Inspect current state before retrying.")
			}
			return failed(safeError(err))
		}
		if _, err = s.db.ExecContext(ctx, "DELETE FROM managed_volumes WHERE name=? AND identity=?", result.ID, result.identity); err != nil {
			return review("Volume removed. Its ownership record could not be cleared.")
		}
		return succeeded("Selected resource removed.")
	default:
		return failed("Unknown operation.")
	}
}

func (s *Service) removeCleanupImage(ctx context.Context, id string) platform.JobResult {
	if err := s.housekeeping.RemoveImage(ctx, id); err != nil {
		if errors.Is(err, ErrUnavailable) {
			return review("Docker did not confirm removal. Inspect current state before retrying.")
		}
		return failed(safeError(err))
	}
	return succeeded("Selected resource removed.")
}
