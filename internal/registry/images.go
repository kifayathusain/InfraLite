package registry

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

const manifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

var ErrPlatform = errors.New("image platform does not match engine")

type ImageRequest struct {
	Reference      string `json:"reference"`
	RegistryID     string `json:"registryId,omitempty"`
	Policy         string `json:"pullPolicy,omitempty"`
	ExpectedDigest string `json:"expectedDigest,omitempty"`
}
type Resolution struct {
	Reference string `json:"reference"`
	Pinned    string `json:"pinned"`
	Digest    string `json:"digest"`
	LocalID   string `json:"localId,omitempty"`
	Platform  string `json:"platform"`
	Source    string `json:"source"`
}
type ImageEngine interface {
	Image(context.Context, string) (docker.Item, error)
	ImagePlatform(context.Context) (oci.Platform, error)
	PullPinned(context.Context, string, string, string, string, oci.Platform) (string, error)
}
type Remote interface {
	Manifest(context.Context, string, string, string, Credential, oci.Platform) (string, error)
	Tags(context.Context, string, string, string, int, Credential) ([]string, string, error)
}
type Images struct {
	registries *Service
	engine     ImageEngine
	remote     Remote
	db         *sql.DB
	jobs       *platform.Jobs
}

func NewImages(registries *Service, engine ImageEngine, remote Remote, db *sql.DB, jobs *platform.Jobs) *Images {
	return &Images{registries: registries, engine: engine, remote: remote, db: db, jobs: jobs}
}
func ParseImage(value string) (reference.Named, error) {
	if strings.TrimSpace(value) != value || len(value) > 255 {
		return nil, ErrInvalid
	}
	named, err := reference.ParseNormalizedNamed(value)
	if err != nil {
		return nil, ErrInvalid
	}
	return reference.TagNameOnly(named), nil
}
func (i *Images) Resolve(ctx context.Context, in ImageRequest) (Resolution, error) {
	if in.Policy == "" {
		in.Policy = "if-missing"
	}
	if in.Policy != "if-missing" && in.Policy != "never" && in.Policy != "always" {
		return Resolution{}, ErrInvalid
	}
	p, err := i.engine.ImagePlatform(ctx)
	if err != nil {
		return Resolution{}, err
	}
	var named reference.Named
	raw := in.Reference
	if !strings.HasPrefix(raw, "sha256:") || len(raw) != 71 {
		named, err = ParseImage(raw)
		if err != nil {
			return Resolution{}, err
		}
		raw = named.String()
	}
	if in.RegistryID != "" {
		if named == nil {
			return Resolution{}, ErrInvalid
		}
		record, err := i.registries.Get(ctx, in.RegistryID)
		if err != nil {
			return Resolution{}, err
		}
		if record.Host != reference.Domain(named) || !i.registries.Allowed(record.Host) {
			return Resolution{}, ErrInvalid
		}
	}
	result := Resolution{Reference: raw, Platform: p.OS + "/" + p.Architecture}
	if in.Policy != "always" {
		item, err := i.engine.Image(ctx, raw)
		if err == nil {
			if item.OS != p.OS || item.Architecture != p.Architecture {
				return result, ErrPlatform
			}
			result.Source, result.LocalID, result.Digest, result.Pinned = "local", item.ID, item.ID, item.ID
			for _, pin := range item.Digests {
				parsed, parseErr := reference.ParseNormalizedNamed(pin)
				canonical, ok := parsed.(reference.Canonical)
				if parseErr == nil && ok && named != nil && reference.TrimNamed(parsed).Name() == reference.TrimNamed(named).Name() {
					result.Digest, result.Pinned = canonical.Digest().String(), pin
					break
				}
			}
			if in.ExpectedDigest != "" && in.ExpectedDigest != result.Digest {
				return result, ErrConflict
			}
			return result, nil
		}
		if !errors.Is(err, docker.ErrMissing) {
			return result, err
		}
		if in.Policy == "never" {
			return result, ErrMissing
		}
	}
	if named == nil {
		return result, ErrMissing
	}
	host, repo := reference.Domain(named), reference.Path(named)
	cred, err := i.registries.Credentials(ctx, in.RegistryID, host)
	if err != nil {
		return result, err
	}
	selector := "latest"
	if t, ok := named.(reference.Tagged); ok {
		selector = t.Tag()
	}
	if c, ok := named.(reference.Canonical); ok {
		selector = c.Digest().String()
	}
	pin, err := i.remote.Manifest(ctx, host, repo, selector, cred, p)
	if err != nil {
		return result, err
	}
	if !validDigest(pin) {
		return result, ErrUnavailable
	}
	if in.ExpectedDigest != "" && in.ExpectedDigest != pin {
		return result, ErrConflict
	}
	result.Source, result.Digest, result.Pinned = "registry", pin, reference.TrimNamed(named).Name()+"@"+pin
	return result, nil
}
func validDigest(v string) bool {
	d, err := digest.Parse(v)
	return err == nil && d.Algorithm() == digest.SHA256
}
func (i *Images) Materialize(ctx context.Context, in ImageRequest, res Resolution) (string, error) {
	if res.Source == "local" {
		_, err := i.db.ExecContext(ctx, "INSERT OR IGNORE INTO protected_images VALUES (?)", res.LocalID)
		return res.LocalID, err
	}
	named, err := ParseImage(res.Pinned)
	if err != nil {
		return "", err
	}
	host := reference.Domain(named)
	cred, err := i.registries.Credentials(ctx, in.RegistryID, host)
	if err != nil {
		return "", err
	}
	p, err := i.engine.ImagePlatform(ctx)
	if err != nil {
		return "", err
	}
	id, err := i.engine.PullPinned(ctx, res.Pinned, host, cred.Username, cred.Password, p)
	if err != nil {
		return "", err
	}
	item, err := i.engine.Image(ctx, id)
	if err != nil {
		return "", err
	}
	if item.OS != p.OS || item.Architecture != p.Architecture {
		return "", ErrPlatform
	}
	if _, err = i.db.ExecContext(ctx, "INSERT OR IGNORE INTO protected_images VALUES (?)", id); err != nil {
		return "", err
	}
	return id, nil
}
func (i *Images) Register(r chi.Router) {
	r.Post("/images/resolve", i.resolve)
	r.Post("/images/resolved-pull", i.pull)
	r.Get("/registries/{id}/tags", i.tags)
}
func (i *Images) resolve(w http.ResponseWriter, r *http.Request) {
	var in ImageRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	result, err := i.Resolve(ctx, in)
	if err != nil {
		Problem(w, r, err)
		return
	}
	platform.JSON(w, 200, result)
}
func (i *Images) pull(w http.ResponseWriter, r *http.Request) {
	var in ImageRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	if _, err := ParseImage(in.Reference); err != nil && !(strings.HasPrefix(in.Reference, "sha256:") && validDigest(in.Reference)) {
		Problem(w, r, ErrInvalid)
		return
	}
	platform.Queue(w, r, i.jobs, "image.resolve-pull", "image:"+in.Reference, in)
}
func (i *Images) Execute(parent context.Context, job platform.Job) platform.JobResult {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	var in ImageRequest
	if json.Unmarshal(job.Payload, &in) != nil {
		return platform.JobResult{State: "failed", Message: "Invalid image request."}
	}
	i.jobs.Progress(ctx, job.ID, "Resolving the requested image.")
	res, err := i.Resolve(ctx, in)
	if err != nil {
		_, _, msg := ErrorInfo(err)
		return platform.JobResult{State: "failed", Message: msg}
	}
	i.jobs.Progress(ctx, job.ID, "Preparing the pinned image in Docker.")
	if _, err = i.Materialize(ctx, in, res); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, docker.ErrUnavailable) {
			return platform.JobResult{State: "needs_review", Message: "Pull interrupted. Inspect local images before retrying."}
		}
		_, _, msg := ErrorInfo(err)
		return platform.JobResult{State: "failed", Message: msg}
	}
	return platform.JobResult{State: "succeeded", Message: "Image available at the resolved digest."}
}
func (i *Images) tags(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	id := chi.URLParam(r, "id")
	record, err := i.registries.Get(ctx, id)
	if err != nil {
		Problem(w, r, err)
		return
	}
	name, err := ParseImage(record.Host + "/" + r.URL.Query().Get("repository"))
	if err != nil || reference.Domain(name) != record.Host {
		Problem(w, r, ErrInvalid)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 200 {
			Problem(w, r, ErrInvalid)
			return
		}
		limit = n
	}
	after := r.URL.Query().Get("cursor")
	if len(after) > 128 {
		Problem(w, r, ErrInvalid)
		return
	}
	cred, err := i.registries.Credentials(ctx, id, record.Host)
	if err != nil {
		Problem(w, r, err)
		return
	}
	items, next, err := i.remote.Tags(ctx, record.Host, reference.Path(name), after, limit, cred)
	if err != nil {
		Problem(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}
func (d *Distribution) Manifest(ctx context.Context, host, repo, selector string, c Credential, p oci.Platform) (string, error) {
	rsp, err := d.request(ctx, host, "/v2/"+repo+"/manifests/"+url.PathEscape(selector), "repository:"+repo+":pull", c, manifestAccept)
	if err != nil {
		return "", err
	}
	defer rsp.Body.Close()
	if err = status(rsp.StatusCode); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(rsp.Body, (4<<20)+1))
	if err != nil || len(data) > 4<<20 {
		return "", ErrUnavailable
	}
	calculated := digest.FromBytes(data).String()
	if header := rsp.Header.Get("Docker-Content-Digest"); header != "" && header != calculated {
		return "", ErrUnavailable
	}
	if validDigest(selector) && selector != calculated {
		return "", ErrConflict
	}
	var doc struct {
		SchemaVersion int              `json:"schemaVersion"`
		Config        oci.Descriptor   `json:"config"`
		Manifests     []oci.Descriptor `json:"manifests"`
	}
	if json.Unmarshal(data, &doc) != nil || doc.SchemaVersion != 2 {
		return "", ErrUnavailable
	}
	if doc.Manifests != nil {
		for _, item := range doc.Manifests {
			if item.Platform != nil && item.Platform.OS == p.OS && item.Platform.Architecture == p.Architecture && (p.Variant == "" || item.Platform.Variant == p.Variant) && validDigest(item.Digest.String()) {
				// Pin the selected platform manifest rather than the mutable tag.
				return item.Digest.String(), nil
			}
		}
		return "", ErrPlatform
	}
	if !validDigest(doc.Config.Digest.String()) {
		return "", ErrUnavailable
	}
	return calculated, nil
}
func (d *Distribution) Tags(ctx context.Context, host, repo, after string, n int, c Credential) ([]string, string, error) {
	params := url.Values{"n": {strconv.Itoa(n)}}
	if after != "" {
		params.Set("last", after)
	}
	rsp, err := d.request(ctx, host, "/v2/"+repo+"/tags/list?"+params.Encode(), "repository:"+repo+":pull", c, "")
	if err != nil {
		return nil, "", err
	}
	defer rsp.Body.Close()
	if err = status(rsp.StatusCode); err != nil {
		return nil, "", err
	}
	var doc struct{ Tags []string }
	if json.NewDecoder(io.LimitReader(rsp.Body, 1<<20)).Decode(&doc) != nil || len(doc.Tags) > n {
		return nil, "", ErrUnavailable
	}
	if doc.Tags == nil {
		doc.Tags = []string{}
	}
	next := ""
	if len(doc.Tags) > 0 && rsp.Header.Get("Link") != "" {
		next = doc.Tags[len(doc.Tags)-1]
	}
	return doc.Tags, next, nil
}
func (DemoProbe) Manifest(_ context.Context, host, repo, selector string, c Credential, _ oci.Platform) (string, error) {
	if c.Username == "denied" {
		return "", ErrDenied
	}
	if selector == "missing" {
		return "", ErrMissing
	}
	if selector == "throttled" {
		return "", ErrThrottled
	}
	if validDigest(selector) {
		return selector, nil
	}
	hash := sha256.Sum256([]byte(host + "/" + repo + ":" + selector))
	return "sha256:" + hex.EncodeToString(hash[:]), nil
}
func (DemoProbe) Tags(_ context.Context, _, _, after string, n int, c Credential) ([]string, string, error) {
	if c.Username == "denied" {
		return nil, "", ErrDenied
	}
	result := []string{}
	for _, tag := range []string{"1", "2", "latest"} {
		if tag > after {
			result = append(result, tag)
		}
	}
	if len(result) > n {
		return result[:n], result[n-1], nil
	}
	return result, "", nil
}
