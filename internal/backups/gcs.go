package backups

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Destination struct {
	ID     string `json:"id"`
	Bucket string `json:"bucket"`
	Prefix string `json:"prefix"`
}
type cloudDeleteRequest struct {
	ConfirmID  string `json:"confirmId"`
	Generation string `json:"generation"`
}
type GCS struct {
	base   string
	client *http.Client
	token  func() (string, error)
}

func (s *Service) Cloud(g *GCS) { s.cloud = g }

var bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$`)
var prefixPattern = regexp.MustCompile(`^[a-zA-Z0-9/_-]{0,200}$`)

func validDestination(d Destination) bool {
	return bucketPattern.MatchString(d.Bucket) && net.ParseIP(d.Bucket) == nil &&
		prefixPattern.MatchString(d.Prefix) && !strings.HasPrefix(d.Prefix, "/") && !strings.Contains(d.Prefix, "//")
}
func (d Destination) object(id, suffix string) string {
	prefix := strings.Trim(d.Prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	return prefix + "infralite/" + id + suffix
}
func (g *GCS) request(ctx context.Context, method, endpoint string, body io.Reader, headers map[string]string) (*http.Response, error) {
	token, err := g.token()
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("GCS access token unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if sized, ok := body.(*io.SectionReader); ok {
		req.ContentLength = sized.Size()
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return g.client.Do(req)
}
func (g *GCS) test(ctx context.Context, d Destination) error {
	res, err := g.request(ctx, "GET", g.base+"/storage/v1/b/"+url.PathEscape(d.Bucket)+"/o?maxResults=1&prefix="+url.QueryEscape(d.object("", "")), nil, nil)
	if err != nil {
		return errors.New("GCS connection failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New("GCS bucket or permission unavailable")
	}
	return nil
}

type objectMetadata struct {
	Generation string            `json:"generation"`
	CRC        string            `json:"crc32c"`
	Size       string            `json:"size"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

const uploadOwner = "infralite-upload"

func (g *GCS) objectURL(d Destination, name string) string {
	return g.base + "/storage/v1/b/" + url.PathEscape(d.Bucket) + "/o/" + url.PathEscape(name)
}

func readUploadMetadata(res *http.Response, size int64, checksum string) (objectMetadata, error) {
	defer res.Body.Close()
	var out objectMetadata
	err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out)
	if err != nil || out.CRC != checksum || out.Size != strconv.FormatInt(size, 10) || !validGeneration(out.Generation) {
		return objectMetadata{}, errors.New("GCS checksum, size or generation mismatch")
	}
	return out, nil
}

func uploadBackoff(ctx context.Context, failures int) error {
	timer := time.NewTimer(time.Duration(1<<failures) * 100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryUpload(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func (g *GCS) startUpload(ctx context.Context, d Destination, name, owner, checksum string, size int64) (*http.Response, error) {
	meta, err := json.Marshal(map[string]any{
		"name": name, "crc32c": checksum, "metadata": map[string]string{uploadOwner: owner},
	})
	if err != nil {
		return nil, err
	}
	endpoint := g.base + "/upload/storage/v1/b/" + url.PathEscape(d.Bucket) + "/o?uploadType=resumable&ifGenerationMatch=0"
	headers := map[string]string{
		"Content-Type": "application/json", "X-Upload-Content-Length": strconv.FormatInt(size, 10),
		"X-Upload-Content-Type": "application/octet-stream",
	}
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			if err := uploadBackoff(ctx, attempt); err != nil {
				return nil, err
			}
		}
		res, err := g.request(ctx, "POST", endpoint, bytes.NewReader(meta), headers)
		if err == nil {
			if !retryUpload(res.StatusCode) {
				return res, nil
			}
			res.Body.Close()
		}
	}
	return nil, errors.New("GCS upload initiation failed")
}

func (g *GCS) upload(ctx context.Context, d Destination, name, owner string, r io.ReaderAt, size int64) (objectMetadata, error) {
	if size <= 0 || !idPattern.MatchString(owner) {
		return objectMetadata{}, errors.New("invalid GCS upload intent")
	}
	h := crc32.New(crc32.MakeTable(crc32.Castagnoli))
	if _, err := io.Copy(h, io.NewSectionReader(r, 0, size)); err != nil {
		return objectMetadata{}, err
	}
	checksum := base64.StdEncoding.EncodeToString(h.Sum(nil))
	res, err := g.startUpload(ctx, d, name, owner, checksum, size)
	if err != nil {
		return objectMetadata{}, err
	}
	session := res.Header.Get("Location")
	res.Body.Close()
	if res.StatusCode == http.StatusPreconditionFailed {
		existing, err := g.request(ctx, "GET", g.objectURL(d, name), nil, nil)
		if err != nil {
			return objectMetadata{}, errors.New("GCS existing object could not be checked")
		}
		if existing.StatusCode != http.StatusOK {
			existing.Body.Close()
			return objectMetadata{}, errors.New("GCS existing object could not be checked")
		}
		o, err := readUploadMetadata(existing, size, checksum)
		if err != nil || o.Metadata[uploadOwner] != owner {
			return objectMetadata{}, errors.New("GCS object already exists and does not match this upload")
		}
		return o, nil
	}
	base, _ := url.Parse(g.base)
	location, err := url.Parse(session)
	if res.StatusCode != http.StatusOK || err != nil || location.Scheme != base.Scheme || location.Host != base.Host || location.User != nil {
		return objectMetadata{}, errors.New("GCS rejected resumable session")
	}
	return g.sendUpload(ctx, session, r, size, checksum)
}

func (g *GCS) sendUpload(ctx context.Context, session string, r io.ReaderAt, size int64, checksum string) (objectMetadata, error) {
	const chunk int64 = 8 << 20
	var offset, limit int64
	failures, probe := 0, false
	for failures < 4 {
		if failures > 0 {
			if err := uploadBackoff(ctx, failures); err != nil {
				return objectMetadata{}, err
			}
		}
		var body io.Reader = bytes.NewReader(nil)
		contentRange := fmt.Sprintf("bytes */%d", size)
		if !probe {
			limit = offset + min(chunk, size-offset)
			body = io.NewSectionReader(r, offset, limit-offset)
			contentRange = fmt.Sprintf("bytes %d-%d/%d", offset, limit-1, size)
		}
		res, err := g.request(ctx, "PUT", session, body, map[string]string{"Content-Range": contentRange})
		if err != nil {
			if ctx.Err() != nil {
				return objectMetadata{}, ctx.Err()
			}
			failures++
			probe = true
			continue
		}
		if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusCreated {
			return readUploadMetadata(res, size, checksum)
		}
		progress := res.Header.Get("Range")
		res.Body.Close()
		switch {
		case res.StatusCode == http.StatusPermanentRedirect: // GCS 308 Resume Incomplete.
			next, err := committedOffset(progress)
			if err != nil || next < offset || next > limit || next >= size {
				return objectMetadata{}, errors.New("invalid GCS committed range")
			}
			if next > offset {
				offset, failures = next, 0
			} else if !probe {
				failures++
			}
			probe = false
		case retryUpload(res.StatusCode):
			failures++
			probe = true
		default:
			return objectMetadata{}, errors.New("GCS refused upload")
		}
	}
	return objectMetadata{}, errors.New("GCS transfer interrupted; local copy retained")
}

func committedOffset(progress string) (int64, error) {
	if progress == "" {
		return 0, nil
	}
	end, ok := strings.CutPrefix(progress, "bytes=0-")
	last, err := strconv.ParseInt(end, 10, 64)
	if !ok || err != nil || last < 0 || last == math.MaxInt64 {
		return 0, errors.New("invalid GCS committed range")
	}
	return last + 1, nil
}

func (s *Service) destination(ctx context.Context, id string) (Destination, error) {
	var d Destination
	err := s.db.QueryRowContext(ctx, "SELECT id,bucket,prefix FROM destinations WHERE id=?", id).Scan(&d.ID, &d.Bucket, &d.Prefix)
	return d, err
}
func (s *Service) upload(ctx context.Context, id, destination string) error {
	if s.cloud == nil {
		return errors.New("GCS is not configured")
	}
	d, err := s.destination(ctx, destination)
	if err != nil {
		return errors.New("destination unavailable")
	}
	b, err := s.get(ctx, id)
	if err != nil {
		return errors.New("backup unavailable")
	}
	if b.RemoteDestination != "" {
		if b.RemoteDestination == destination && validGeneration(b.RemoteGeneration) {
			return nil
		}
		return errors.New("backup already has a recorded cloud copy")
	}
	f, err := s.verifiedFile(ctx, b)
	if err != nil {
		return err
	}
	defer f.Close()
	var owner string
	err = s.db.QueryRowContext(ctx, `INSERT INTO backup_uploads(backup_id,destination_id,intent_id) VALUES (?,?,?)
		ON CONFLICT(backup_id) DO UPDATE SET destination_id=excluded.destination_id
		WHERE backup_uploads.destination_id=excluded.destination_id RETURNING intent_id`, id, d.ID, platform.RandomToken()).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("retry the pending upload to its original destination")
	}
	if err != nil {
		return errors.New("cloud upload intent could not be saved")
	}
	name := d.object(b.ID, ".dump")
	object, err := s.cloud.upload(ctx, d, name, owner, f, b.Bytes)
	if err != nil {
		return err
	}
	// Keep manifest bytes stable if a local restore changes verification.
	b.PendingDestination = ""
	b.Verification = "archive_checked"
	if b.Format == globalsFormat {
		b.Verification = "globals_exported"
	}
	manifest, err := json.Marshal(map[string]any{"backup": b, "object": name, "generation": object.Generation})
	if err != nil {
		return err
	}
	manifestObject, err := s.cloud.upload(ctx, d, d.object(b.ID, ".json"), owner, bytes.NewReader(manifest), int64(len(manifest)))
	if err != nil {
		return err
	}
	if err = s.finishUpload(ctx, b.ID, d.ID, owner, object.Generation, manifestObject.Generation); err != nil {
		return errors.New("GCS manifest published but catalog update failed")
	}
	return nil
}
func (s *Service) finishUpload(ctx context.Context, id, destination, owner, generation, manifestGeneration string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var claimed string
	if err = tx.QueryRowContext(ctx, "DELETE FROM backup_uploads WHERE backup_id=? AND destination_id=? AND intent_id=? RETURNING backup_id", id, destination, owner).Scan(&claimed); err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, `UPDATE backup_sets SET remote_generation=?,remote_destination=?,remote_manifest_generation=?
		WHERE id=? AND remote_destination='' RETURNING id`, generation, destination, manifestGeneration, id).Scan(&claimed); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) cloudRoutes(r chi.Router) {
	r.Post("/backups/{id}/cloud-delete", func(w http.ResponseWriter, r *http.Request) {
		var in cloudDeleteRequest
		if !platform.Decode(w, r, &in) {
			return
		}
		b, err := s.get(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			problem(w, r, err)
			return
		}
		if in.ConfirmID != b.ID {
			platform.Problem(w, r, 422, "confirmation_required", "Type the exact backup ID.")
			return
		}
		if !validGeneration(in.Generation) || in.Generation != b.RemoteGeneration {
			platform.Problem(w, r, 409, "stale_cloud_generation", "Reload backup history and confirm the current cloud copy.")
			return
		}
		s.submit(w, r, "backup.cloud-delete", "backup:"+b.ID, in)
	})
	r.Get("/destinations", func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.db.QueryContext(r.Context(), "SELECT id,bucket,prefix FROM destinations ORDER BY id LIMIT 200")
		if err != nil {
			problem(w, r, err)
			return
		}
		defer rows.Close()
		items := []Destination{}
		for rows.Next() {
			var d Destination
			if err = rows.Scan(&d.ID, &d.Bucket, &d.Prefix); err != nil {
				problem(w, r, err)
				return
			}
			items = append(items, d)
		}
		if rows.Err() != nil {
			problem(w, r, rows.Err())
			return
		}
		platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": ""})
	})
	r.Post("/destinations", func(w http.ResponseWriter, r *http.Request) {
		var d Destination
		if !platform.Decode(w, r, &d) {
			return
		}
		if !validDestination(d) {
			platform.Problem(w, r, 422, "invalid_destination", "Invalid bucket or prefix.")
			return
		}
		d.Prefix = strings.TrimSuffix(d.Prefix, "/")
		d.ID = platform.RandomToken()
		err := s.db.QueryRowContext(r.Context(), `INSERT INTO destinations VALUES(?,?,?)
			ON CONFLICT(bucket,prefix) DO NOTHING RETURNING id`, d.ID, d.Bucket, d.Prefix).Scan(&d.ID)
		if errors.Is(err, sql.ErrNoRows) {
			platform.Problem(w, r, 409, "destination_exists", "That bucket and prefix are already registered.")
			return
		}
		if err != nil {
			problem(w, r, err)
			return
		}
		platform.JSON(w, 201, d)
	})
	r.Post("/destinations/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		d, err := s.destination(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			problem(w, r, err)
			return
		}
		if s.cloud == nil {
			platform.Problem(w, r, 503, "gcs_disabled", "GCS access is not configured.")
			return
		}
		if err = s.cloud.test(r.Context(), d); err != nil {
			platform.Problem(w, r, 503, "gcs_failed", "GCS connection or permission check failed.")
			return
		}
		platform.JSON(w, 200, map[string]bool{"connected": true})
	})
	r.Post("/backups/{id}/upload", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DestinationID string `json:"destinationId"`
		}
		if !platform.Decode(w, r, &req) {
			return
		}
		b, err := s.get(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			problem(w, r, err)
			return
		}
		if !idPattern.MatchString(req.DestinationID) {
			platform.Problem(w, r, 422, "invalid_destination", "Select a destination.")
			return
		}
		if _, err = s.destination(r.Context(), req.DestinationID); err != nil {
			problem(w, r, err)
			return
		}
		if (b.PendingDestination != "" && b.PendingDestination != req.DestinationID) ||
			(b.RemoteDestination != "" && b.RemoteDestination != req.DestinationID) {
			platform.Problem(w, r, 409, "cloud_destination_conflict", "This backup is associated with another cloud destination.")
			return
		}
		s.submit(w, r, "backup.upload", "backup:"+b.ID, req)
	})
}

func (g *GCS) remove(ctx context.Context, d Destination, name, generation string) error {
	if !validGeneration(generation) {
		return errors.New("invalid remote generation")
	}
	endpoint := g.objectURL(d, name) + "?generation=" + url.QueryEscape(generation) + "&ifGenerationMatch=" + url.QueryEscape(generation)
	res, err := g.request(ctx, "DELETE", endpoint, nil, nil)
	if err != nil {
		return errors.New("GCS deletion request failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusNotFound {
		return errors.New("GCS deletion refused; object identity or permission may have changed")
	}
	return nil
}
func (s *Service) deleteCloud(ctx context.Context, in cloudDeleteRequest) error {
	s.expiryMu.Lock()
	defer s.expiryMu.Unlock()
	// Keep a verified local copy before removing the exact remote generation.
	b, err := s.get(ctx, in.ConfirmID)
	if err != nil {
		return err
	}
	if !validGeneration(in.Generation) || b.RemoteGeneration != in.Generation {
		return errors.New("cloud generation changed; reload backup history before retrying")
	}
	var inUse bool
	if err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE operation='backup.restore'
		AND state IN ('queued','running') AND json_extract(payload,'$.backupId')=?)`, b.ID).Scan(&inUse); err != nil {
		return err
	}
	if inUse {
		return errors.New("a queued or running restore uses this cloud copy")
	}
	f, err := s.verifiedFile(ctx, b)
	if err != nil {
		return errors.New("local verified copy required")
	}
	f.Close()
	return s.deleteCloudObjects(ctx, b)
}

func (s *Service) deleteCloudObjects(ctx context.Context, b Backup) error {
	if s.cloud == nil {
		return errors.New("GCS is not configured")
	}
	var manifestGeneration string
	if err := s.db.QueryRowContext(ctx, "SELECT remote_manifest_generation FROM backup_sets WHERE id=? AND remote_destination=? AND remote_generation=?", b.ID, b.RemoteDestination, b.RemoteGeneration).Scan(&manifestGeneration); err != nil {
		return errors.New("cloud backup not found")
	}
	if !validGeneration(manifestGeneration) || !validGeneration(b.RemoteGeneration) {
		return errors.New("cloud backup generations unavailable")
	}
	d, err := s.destination(ctx, b.RemoteDestination)
	if err != nil {
		return errors.New("destination unavailable")
	}
	if err = s.cloud.remove(ctx, d, d.object(b.ID, ".json"), manifestGeneration); err != nil {
		return err
	}
	if err = s.cloud.remove(ctx, d, d.object(b.ID, ".dump"), b.RemoteGeneration); err != nil {
		return errors.New("cloud manifest removed but archive deletion declined")
	}
	query := "UPDATE backup_sets SET remote_destination='',remote_generation='',remote_manifest_generation='' WHERE id=? AND remote_destination=? AND remote_generation=?"
	if b.LocalExpired {
		query = "DELETE FROM backup_sets WHERE id=? AND remote_destination=? AND remote_generation=?"
	}
	_, err = s.db.ExecContext(ctx, query, b.ID, b.RemoteDestination, b.RemoteGeneration)
	if err != nil {
		return errors.New("remote objects removed but catalog update failed")
	}
	return nil
}

func (s *Service) fetchCloud(ctx context.Context, b Backup) (*os.File, func(), error) {
	if s.cloud == nil || b.RemoteDestination == "" {
		return nil, nil, errors.New("cloud copy unavailable")
	}
	generation, err := strconv.ParseUint(b.RemoteGeneration, 10, 64)
	if err != nil || generation == 0 || b.Bytes <= 0 {
		return nil, nil, errors.New("invalid cloud catalog metadata")
	}
	d, err := s.destination(ctx, b.RemoteDestination)
	if err != nil {
		return nil, nil, err
	}
	if err = os.MkdirAll(s.dir, 0700); err != nil {
		return nil, nil, err
	}
	tmp, err := os.CreateTemp(s.dir, "cloud-restore-*.partial")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.Remove(tmp.Name()) }
	endpoint := s.cloud.objectURL(d, d.object(b.ID, ".dump")) + "?alt=media&generation=" + b.RemoteGeneration + "&ifGenerationMatch=" + b.RemoteGeneration
	res, err := s.cloud.request(ctx, "GET", endpoint, nil, nil)
	if err != nil {
		tmp.Close()
		cleanup()
		return nil, nil, errors.New("cloud download unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		tmp.Close()
		cleanup()
		return nil, nil, errors.New("cloud generation unavailable")
	}
	n, err := io.Copy(tmp, io.LimitReader(res.Body, b.Bytes+1))
	err = errors.Join(err, tmp.Close())
	if err != nil || n != b.Bytes {
		cleanup()
		return nil, nil, errors.New("cloud download size mismatch")
	}
	f, err := s.verifiedFileAt(ctx, b, tmp.Name())
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return f, cleanup, nil
}

func validGeneration(v string) bool {
	n, err := strconv.ParseUint(v, 10, 64)
	return err == nil && n > 0
}
