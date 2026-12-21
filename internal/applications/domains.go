package applications

import (
	"context"
	"errors"
)

type Domains struct {
	Domain  string   `json:"domain"`
	Aliases []string `json:"aliases,omitempty"`
	TLS     string   `json:"tls,omitempty"`
}
type PublishRequest struct {
	AppID, ContainerID, NetworkID string
	Port                          int
	HealthPath                    string
	Domains                       *Domains
}
type Publication struct {
	Revision    string
	DNS         string
	Certificate string
	NeedsReview bool
}
type ProxySwitcher interface {
	CheckPublication(context.Context, string, *Domains) error
	Publish(context.Context, string, string, PublishRequest) (Publication, error)
	UndoPublication(context.Context, string) error
}

var errPublication = errors.New("application domain publication is unavailable")

func (s *Service) Proxy(switcher ProxySwitcher) { s.proxy = switcher }
func (s *Service) checkDomains(ctx context.Context, c Config) error {
	if c.Domains == nil {
		return nil
	}
	if s.proxy == nil {
		return errPublication
	}
	return s.proxy.CheckPublication(ctx, c.NetworkID, c.Domains)
}
