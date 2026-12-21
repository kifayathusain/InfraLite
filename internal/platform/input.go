package platform

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func Decode(w http.ResponseWriter, r *http.Request, out any) bool {
	if media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(media) != "application/json" {
		Problem(w, r, 400, "invalid_json", "Send a JSON request body.")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		Problem(w, r, 400, "invalid_json", "The JSON request is malformed or contains unknown fields.")
		return false
	}
	return true
}
