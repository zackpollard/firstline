package monitor

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/probe"
)

// look checks a monitor's address, from its runner if it has one.
func (s *Service) look(ctx context.Context, m domain.Monitor) (domain.ProbeResult, error) {
	if m.RunnerID == nil {
		return s.probe(ctx, m), nil
	}
	setDefaults(&m)
	return s.Runners.Probe(ctx, m)
}

func (s *Service) probe(ctx context.Context, m domain.Monitor) domain.ProbeResult {
	setDefaults(&m) // config files store monitors as they're written
	headers, err := s.fillSecrets(ctx, m.Config.Headers)
	if err != nil {
		return domain.ProbeResult{Problem: err.Error()}
	}
	return probe.Run(ctx, m.Kind, m.Config, probe.Options{Timeout: time.Duration(m.TimeoutSeconds) * time.Second, Headers: headers, Now: s.Clock.Now})
}

var secretRef = regexp.MustCompile(`\{\{\s*secret\.([a-z0-9_]{1,64})\s*\}\}`)

// fillSecrets replaces {{secret.name}} with stored secrets, so a monitor's settings
// never hold a credential.
func (s *Service) fillSecrets(ctx context.Context, headers map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(headers))
	for name, value := range headers {
		for _, ref := range secretRef.FindAllStringSubmatch(value, -1) {
			// Monitors from config files don't pass through validate.
			if slices.Contains(core.GeneratedSecrets, ref[1]) {
				return nil, fmt.Errorf("%s belongs to Firstline and can't be sent anywhere", ref[1])
			}
			secret, err := s.Secrets.Secret(ctx, ref[1])
			if err != nil {
				return nil, err
			}
			if secret == "" {
				return nil, fmt.Errorf("there's no stored secret called %s", ref[1])
			}
			value = strings.ReplaceAll(value, ref[0], secret)
		}
		out[name] = value
	}
	return out, nil
}
