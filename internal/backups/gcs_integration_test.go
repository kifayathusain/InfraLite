package backups

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

type fakeGCSObject struct {
	name string
	data []byte
	meta objectMetadata
}

type fakeGCSBucket struct {
	t                                          *testing.T
	mu                                         sync.Mutex
	objects, sessions                          map[string]fakeGCSObject
	publications                               []string
	refuseManifest, foreignOwner, staleArchive bool
}

func (f *fakeGCSBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer fixture" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	const objectPath = "/storage/v1/b/fixture-bucket/o"
	if r.URL.Path == objectPath && r.Method == http.MethodGet {
		if r.URL.Query().Get("prefix") != "scheduled/infralite/" {
			f.t.Error("bucket probe used the wrong prefix")
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.URL.Path == "/upload"+objectPath && r.Method == http.MethodPost {
		f.start(w, r)
		return
	}
	if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/session/") {
		f.commit(w, r)
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, objectPath+"/")
	if !ok {
		f.t.Error("unexpected fake GCS request", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	obj, found := f.objects[name]
	if !found {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("alt") == "" {
		meta := obj.meta
		if f.foreignOwner {
			meta.Metadata = map[string]string{uploadOwner: "foreign"}
		}
		_ = json.NewEncoder(w).Encode(meta)
		return
	}
	if r.URL.Query().Get("generation") != obj.meta.Generation ||
		r.URL.Query().Get("ifGenerationMatch") != obj.meta.Generation {
		f.t.Error("request did not pin the object generation")
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if f.staleArchive && strings.HasSuffix(name, ".dump") {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		delete(f.objects, name)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		_, _ = w.Write(obj.data)
	default:
		f.t.Error("unexpected cloud object operation", r.Method)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeGCSBucket) start(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
		objectMetadata
	}
	err := json.NewDecoder(r.Body).Decode(&in)
	if err != nil || !strings.HasPrefix(in.Name, "scheduled/infralite/") ||
		!idPattern.MatchString(in.Metadata[uploadOwner]) || r.URL.Query().Get("ifGenerationMatch") != "0" {
		f.t.Error("upload was not scoped to an intent and create-only prefix", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.HasSuffix(in.Name, ".json") && f.refuseManifest {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if _, exists := f.objects[in.Name]; exists {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	session := "/session/" + strconv.Itoa(len(f.sessions)+1)
	in.Size = r.Header.Get("X-Upload-Content-Length")
	f.sessions[session] = fakeGCSObject{name: in.Name, meta: in.objectMetadata}
	w.Header().Set("Location", "http://"+r.Host+session)
}

func (f *fakeGCSBucket) commit(w http.ResponseWriter, r *http.Request) {
	obj, ok := f.sessions[r.URL.Path]
	obj.data, _ = io.ReadAll(io.LimitReader(r.Body, 8<<20))
	hash := crc32.New(crc32.MakeTable(crc32.Castagnoli))
	_, _ = hash.Write(obj.data)
	if !ok || obj.meta.CRC != base64.StdEncoding.EncodeToString(hash.Sum(nil)) ||
		obj.meta.Size != strconv.Itoa(len(obj.data)) ||
		r.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-%d/%d", len(obj.data)-1, len(obj.data)) {
		f.t.Error("invalid upload bytes or checksum")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.HasSuffix(obj.name, ".json") {
		var manifest struct {
			Object     string
			Generation string
			Backup     Backup
		}
		err := json.Unmarshal(obj.data, &manifest)
		archive, found := f.objects[manifest.Object]
		if err != nil || !found || archive.meta.Generation != manifest.Generation ||
			manifest.Backup.Checksum == "" || manifest.Backup.PendingDestination != "" {
			f.t.Error("manifest was not published after the checked archive")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	f.publications = append(f.publications, obj.name)
	obj.meta.Generation = strconv.Itoa(40 + len(f.publications))
	f.objects[obj.name] = obj
	_ = json.NewEncoder(w).Encode(obj.meta)
}

func TestLocalPostgresGCS(t *testing.T) {
	fx := newLocalPostgresFixture(t)
	ctx, s := fx.ctx, fx.service
	d := Destination{ID: platform.RandomToken(), Bucket: "fixture-bucket", Prefix: "scheduled"}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO destinations VALUES(?,?,?)", d.ID, d.Bucket, d.Prefix); err != nil {
		t.Fatal(err)
	}
	in, now := dueSchedule(t, fx, d.ID)
	b := olderDump(t, fx, in, now.AddDate(0, 0, -3))
	remote := &fakeGCSBucket{
		t: t, refuseManifest: true, sessions: make(map[string]fakeGCSObject),
		objects: map[string]fakeGCSObject{"outside-scope.dump": {}},
	}
	server := httptest.NewServer(remote)
	defer server.Close()
	token := filepath.Join(t.TempDir(), "storage-token")
	if err := os.WriteFile(token, []byte("fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	g := NewGCS(token)
	g.base = server.URL
	s.Cloud(g)
	if err := g.test(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := s.upload(ctx, b.ID, d.ID); err == nil {
		t.Fatal("published a backup with a denied manifest")
	}
	pending, err := s.get(ctx, b.ID)
	if err != nil || pending.PendingDestination != d.ID || pending.RemoteDestination != "" {
		t.Fatal("failed upload was advertised as a complete cloud copy", pending, err)
	}
	fresh := olderDump(t, fx, in, now)
	if err = s.retain(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	f, err := s.verifiedFile(ctx, b)
	if err != nil {
		t.Fatal("retention removed the local copy for a pending upload", err)
	}
	f.Close()

	dir := filepath.Dir(s.dir)
	if err = s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenLocalBackupService(t, ctx, dir)
	s.Cloud(g)
	fx.service = s
	remote.mu.Lock()
	remote.refuseManifest, remote.foreignOwner = false, true
	remote.mu.Unlock()
	if err = s.upload(ctx, b.ID, d.ID); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatal("accepted an object without this upload's ownership marker", err)
	}
	remote.mu.Lock()
	remote.foreignOwner = false
	remote.mu.Unlock()
	// Lose the local commit after both cloud objects have been written.
	if _, err = s.db.ExecContext(ctx, `CREATE TRIGGER block_cloud_catalog BEFORE UPDATE OF remote_generation ON backup_sets
		BEGIN SELECT RAISE(ABORT, 'fixture catalog failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err = s.upload(ctx, b.ID, d.ID); err == nil || !strings.Contains(err.Error(), "catalog update failed") {
		t.Fatal("expected the simulated catalog failure", err)
	}
	if _, err = s.db.ExecContext(ctx, "DROP TRIGGER block_cloud_catalog"); err != nil {
		t.Fatal(err)
	}
	if err = s.upload(ctx, b.ID, d.ID); err != nil {
		t.Fatal("could not reconcile the completed objects", err)
	}
	b, err = s.get(ctx, b.ID)
	if err != nil || b.PendingDestination != "" || b.RemoteDestination != d.ID || b.RemoteGeneration != "41" {
		t.Fatal("unexpected final backup catalog", b, err)
	}
	remote.mu.Lock()
	got := strings.Join(remote.publications, ",")
	remote.mu.Unlock()
	if want := d.object(b.ID, ".dump") + "," + d.object(b.ID, ".json"); got != want {
		t.Fatal("archive and manifest were not published once in the expected order", got)
	}
	verifyLocalFixtureRestore(t, fx, b.ID, true)

	remove := cloudDeleteRequest{ConfirmID: b.ID, Generation: b.RemoteGeneration}
	remote.mu.Lock()
	remote.staleArchive = true
	remote.mu.Unlock()
	if err = s.deleteCloud(ctx, remove); err == nil {
		t.Fatal("deleted a stale archive generation")
	}
	remote.mu.Lock()
	remote.staleArchive = false
	remote.mu.Unlock()
	if err = s.deleteCloud(ctx, remove); err != nil {
		t.Fatal("retry could not finish exact-generation deletion", err)
	}
	remote.mu.Lock()
	remaining := len(remote.objects)
	_, untouched := remote.objects["outside-scope.dump"]
	remote.mu.Unlock()
	if remaining != 1 || !untouched {
		t.Fatal("cleanup did not preserve the unrelated object")
	}
	b, err = s.get(ctx, b.ID)
	if err != nil || b.RemoteDestination != "" {
		t.Fatal("wrong catalog after cloud deletion", b, err)
	}
	f, err = s.verifiedFile(ctx, b)
	if err != nil {
		t.Fatal("remote deletion affected the local archive", err)
	}
	f.Close()
}
