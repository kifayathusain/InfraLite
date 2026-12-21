package backups

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestM26ResumeCommittedRange(t *testing.T) {
	const firstChunk = 8 << 20
	const committed = 256 << 10
	data := bytes.Repeat([]byte{0xbe, 0xef}, (firstChunk+committed/2)/2)
	checksum := crc32.New(crc32.MakeTable(crc32.Castagnoli))
	_, _ = checksum.Write(data)
	crc := base64.StdEncoding.EncodeToString(checksum.Sum(nil))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Header().Set("Location", "http://"+r.Host+"/session")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, firstChunk+1))
		if err != nil {
			t.Error(err)
		}
		switch requests.Add(1) {
		case 1:
			want := fmt.Sprintf("bytes 0-%d/%d", firstChunk-1, len(data))
			if r.Header.Get("Content-Range") != want || !bytes.Equal(body, data[:firstChunk]) {
				t.Error("unexpected first chunk")
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			if r.Header.Get("Content-Range") != fmt.Sprintf("bytes */%d", len(data)) || len(body) != 0 {
				t.Error("status probe sent unexpected bytes")
			}
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", committed-1))
			w.WriteHeader(308)
		case 3:
			want := fmt.Sprintf("bytes %d-%d/%d", committed, len(data)-1, len(data))
			if r.Header.Get("Content-Range") != want || !bytes.Equal(body, data[committed:]) {
				t.Error("upload did not resume at the server's committed range")
			}
			_ = json.NewEncoder(w).Encode(objectMetadata{Generation: "42", CRC: crc, Size: strconv.Itoa(len(data))})
		default:
			t.Error("unexpected upload request")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	g := newGCS(func() (string, error) { return "fixture", nil })
	g.base = server.URL
	result, err := g.upload(t.Context(), Destination{Bucket: "fixture-bucket"}, "infralite/test.dump", platform.RandomToken(), bytes.NewReader(data), int64(len(data)))
	if err != nil || result.Generation != "42" || requests.Load() != 3 {
		t.Fatal("resumable transfer failed", result, err)
	}
}
