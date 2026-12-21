package docker

import (
	"context"
	"io"
	"strings"
	"time"
)

func (d *Demo) Logs(ctx context.Context, id string, options LogOptions) (LogSource, error) {
	if _, err := d.Container(ctx, id); err != nil {
		return LogSource{}, err
	}
	log := ""
	if options.Stream != "stderr" && options.Since == "" {
		log = "2026-01-01T00:00:00Z demo echo is ready\n"
	}
	if !options.Follow {
		return LogSource{Body: io.NopCloser(strings.NewReader(log))}, nil
	}
	reader, writer := io.Pipe()
	go func() {
		defer writer.Close()
		stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
		defer stop()
		if log != "" {
			if _, err := io.WriteString(writer, log); err != nil {
				return
			}
		}
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case at := <-ticker.C:
				if options.Stream != "stderr" {
					if _, err := io.WriteString(writer, at.UTC().Format(time.RFC3339)+" demo echo heartbeat\n"); err != nil {
						return
					}
				}
			}
		}
	}()
	return LogSource{Body: reader}, nil
}
