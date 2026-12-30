package monitor

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/probe"
)

// look checks a monitor's address, from its runner if it has one. An app report instead asks the
// app, and reads the problems out of the answer it gets.
func (s *Service) look(ctx context.Context, m domain.Monitor) (domain.ProbeResult, *appreport.Report, error) {
	if m.Kind == domain.MonitorApp {
		return s.ask(ctx, m)
	}
	if m.RunnerID == nil {
		return s.probe(ctx, m), nil, nil
	}
	setDefaults(&m)
	r, err := s.Runners.Probe(ctx, m)
	return r, nil, err
}

// ask puts the monitor's named request to the app. The answer is read where it arrives, so the
// report comes back ready; a refusal or an unreadable answer is a problem of the look.
func (s *Service) ask(ctx context.Context, m domain.Monitor) (domain.ProbeResult, *appreport.Report, error) {
	answer, err := s.Apps.Ask(ctx, m)
	if err != nil {
		return domain.ProbeResult{}, nil, err
	}
	result := domain.ProbeResult{LatencyMS: answer.LatencyMS}
	switch {
	case answer.NotAsked != "":
		result.NotChecked = answer.NotAsked
	case answer.Problem != "":
		result.Problem = answer.Problem
	case answer.Report == nil:
		// An answer with nothing in it is not a good look, whoever gave it.
		result.NotChecked = "the ask gave no answer"
	default:
		return result, answer.Report, nil
	}
	return result, nil, nil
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
