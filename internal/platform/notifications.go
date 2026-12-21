package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// Job notices deliberately omit target, actor, payload, request and provider
// messages. Notifications are best-effort; SQLite remains authoritative.
type JobNotice struct {
	ID    string `json:"id"`
	State string `json:"state"`
}
type NoticeSender interface {
	Send(context.Context, JobNotice) error
}
type Webhook struct {
	endpoint string
	client   *http.Client
}

func NewWebhook(endpoint string) (*Webhook, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("notification endpoint must be HTTPS without userinfo, query or fragment")
	}
	return &Webhook{endpoint: u.String(), client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (w *Webhook) Send(ctx context.Context, n JobNotice) error {
	body, err := json.Marshal(n)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.endpoint, bytes.NewReader(body))
		if err != nil {
			return errors.New("notification request invalid")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", n.ID+":"+n.State)
		response, err := w.client.Do(req)
		if err == nil {
			response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				return nil
			}
			if response.StatusCode != 429 && response.StatusCode < 500 {
				return errors.New("notification declined")
			}
		}
		if attempt == 2 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 250 * time.Millisecond):
		}
	}
	return errors.New("notification delivery failed")
}
func (j *Jobs) ConfigureNotifications(sender NoticeSender) {
	j.sender = sender
	if sender != nil {
		j.notices = make(chan JobNotice, 32)
	}
}
func (j *Jobs) sendNotice(n JobNotice) {
	if j.sender == nil {
		return
	}
	select {
	case j.notices <- n:
	default:
		j.LogError(errors.New("notification queue full; consult job history"))
	}
}
func (j *Jobs) RunNotifications(ctx context.Context) {
	if j.sender == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-j.notices:
			bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := j.sender.Send(bounded, n)
			cancel()
			if err != nil && ctx.Err() == nil {
				j.LogError(errors.New("notification delivery failed; job outcome unchanged"))
			}
		}
	}
}
