package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type LogOptions struct {
	Tail   int
	Stream string
	Since  string
	Follow bool
}
type LogSource struct {
	Body        io.ReadCloser
	Multiplexed bool
}

func LogReader(source LogSource) io.Reader {
	if source.Multiplexed {
		return &dockerFrames{reader: source.Body}
	}
	return source.Body
}

type dockerFrames struct {
	reader    io.Reader
	remaining int64
}

func (f *dockerFrames) Read(p []byte) (int, error) {
	for f.remaining == 0 {
		var header [8]byte
		if _, err := io.ReadFull(f.reader, header[:]); err != nil {
			return 0, err
		}
		if header[0] != 1 && header[0] != 2 {
			return 0, errors.New("invalid Docker log frame")
		}
		f.remaining = int64(binary.BigEndian.Uint32(header[4:]))
	}
	part := p[:min(int64(len(p)), f.remaining)]
	n, err := f.reader.Read(part)
	f.remaining -= int64(n)
	return n, err
}
func (s *Service) logs(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	options := LogOptions{Tail: 100, Stream: params.Get("stream"), Since: params.Get("since"), Follow: params.Get("follow") == "1"}
	if options.Stream == "" {
		options.Stream = "both"
	}
	invalid := options.Stream != "stdout" && options.Stream != "stderr" && options.Stream != "both"
	if raw := params.Get("tail"); raw != "" {
		count, err := strconv.Atoi(raw)
		if err != nil || count < 1 || count > 500 {
			invalid = true
		} else {
			options.Tail = count
		}
	}
	if options.Since != "" {
		if _, err := time.Parse(time.RFC3339, options.Since); err != nil {
			invalid = true
		}
	}
	download := params.Get("download") == "1"
	if invalid || download && options.Follow {
		platform.Problem(w, r, 422, "invalid_log_filter", "Choose up to 500 lines and a valid stream and timestamp.")
		return
	}
	select {
	case s.logSlots <- struct{}{}:
		defer func() { <-s.logSlots }()
	default:
		platform.Problem(w, r, 429, "stream_limit", "Too many active log streams.")
		return
	}
	timeout := 10 * time.Second
	if options.Follow {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	c, err := s.current(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	source, err := s.lifecycle.Logs(ctx, c.ID, options)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer source.Body.Close()
	if options.Follow {
		done := make(chan struct{})
		defer close(done)
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					if !s.auth.StillSignedIn(r.WithContext(ctx)) {
						cancel()
						return
					}
				}
			}
		}()
	}
	var reader io.Reader = source.Body
	if source.Multiplexed {
		reader = &dockerFrames{reader: reader}
	}
	const logLimit = 512 << 10
	buffer := bufio.NewReaderSize(io.LimitReader(reader, logLimit), 4096)
	controller := http.NewResponseController(w)
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case options.Follow:
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "no")
		_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err = w.Write([]byte(": connected\n\n")); err != nil || controller.Flush() != nil {
			return
		}
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if download {
			w.Header().Set("Content-Disposition", `attachment; filename="container-logs.txt"`)
		}
	}
	for ctx.Err() == nil {
		segment, readErr := buffer.ReadSlice('\n')
		if len(segment) > 0 {
			_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if options.Follow {
				line, _ := json.Marshal(string(segment))
				if _, err = fmt.Fprintf(w, "event: log\ndata: %s\n\n", line); err != nil || controller.Flush() != nil {
					return
				}
			} else if _, err = w.Write(segment); err != nil {
				return
			}
		}
		if readErr != nil && !errors.Is(readErr, bufio.ErrBufferFull) {
			break
		}
	}
}
