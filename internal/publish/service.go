package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store    *store.Store
	Renderer core.SnapshotRenderer
	Settings core.SettingsReader
	Secrets  core.Secrets
	Clock    clock.Clock
	Log      *slog.Logger
}

type Service struct {
	Deps
	client *http.Client
}

var _ core.Ticker = (*Service)(nil)

func New(d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d, outbound.Client(outbound.Options{})}
}

// uploadTime is less than the minute after which an unfinished attempt is retried.
const uploadTime = 55 * time.Second

// requested asks for a publish although nothing on the page changed.
const requested = "publish.requested"

func (*Service) Name() string { return "publish" }
func (*Service) Wakes() []string {
	return []string{
		core.EventIncidentOpened, core.EventIncidentResolved, core.EventIncidentMerged, core.EventIncidentUpdated, core.EventIncidentReopened,
		core.EventUpdatePosted, core.EventComponentStatus, core.EventComponentsChanged,
		core.EventMaintenance, core.EventSettingsChanged, requested,
	}
}

func (s *Service) Status(ctx context.Context) ([]core.PublishTargetStatus, error) {
	cfg, err := s.Settings.Settings(ctx)
	if err != nil {
		return nil, err
	}
	out := []core.PublishTargetStatus{}
	for _, t := range cfg.Publish.Targets {
		c, ok, err := s.Store.Cursor(ctx, "publish:"+t.ID)
		if err != nil {
			return nil, err
		}
		v := core.PublishTargetStatus{TargetID: t.ID, LastAttempt: c.AttemptedAt, LastError: c.LastError}
		if c.LastError == store.PublishClaim && c.AttemptedAt != nil && s.Clock.Now().Before(c.AttemptedAt.Add(time.Minute)) {
			v.LastError = ""
		}
		if ok && c.Seq >= 0 {
			v.LastSuccess = &c.UpdatedAt
		}
		out = append(out, v)
	}
	return out, nil
}

// The request must survive a throttled attempt and a leadership change.
func (s *Service) PublishNow(ctx context.Context) error {
	return s.Store.AppendEvent(ctx, domain.Event{Type: requested})
}

func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	// Settings are part of the snapshot. Read the watermark first so a
	// concurrent edit to a target cannot be skipped by the next tick.
	latest, relevant, err := s.Store.PublishWatermarks(ctx)
	if err != nil {
		return time.Time{}, err
	}
	cfg, err := s.Settings.Settings(ctx)
	if err != nil {
		return time.Time{}, err
	}
	now := s.Clock.Now()
	var next time.Time
	results := make(chan error, len(cfg.Publish.Targets))
	jobs := 0
	for _, t := range cfg.Publish.Targets {
		if !t.Enabled {
			continue
		}
		name := "publish:" + t.ID
		c, exists, err := s.Store.Cursor(ctx, name)
		if err != nil {
			return next, err
		}
		if exists && c.Seq >= relevant && c.LastError == "" {
			due := c.UpdatedAt.Add(15 * time.Minute)
			if c.AttemptedAt != nil {
				due = c.AttemptedAt.Add(15 * time.Minute)
			}
			if now.Before(due) {
				if next.IsZero() || due.Before(next) {
					next = due
				}
				continue
			}
		}
		if c.AttemptedAt != nil {
			delay := 10 * time.Second
			if c.LastError != "" {
				delay = time.Minute
			}
			due := c.AttemptedAt.Add(delay)
			if now.Before(due) {
				if next.IsZero() || due.Before(next) {
					next = due
				}
				continue
			}
		}
		claimed, err := s.Store.ClaimPublish(ctx, name, c, exists, now)
		if err != nil {
			return next, err
		}
		if !claimed {
			continue
		}
		jobs++
		go func() {
			work, cancel := context.WithTimeout(ctx, uploadTime)
			defer cancel()
			problem := ""
			if err := s.upload(work, t); err != nil {
				problem = err.Error()
				if errors.Is(work.Err(), context.DeadlineExceeded) {
					problem = fmt.Sprintf("the upload didn't finish within %s", uploadTime)
				}
				s.Log.Warn("Could not publish the status page", "target", t.ID, "problem", problem)
			}
			err := s.Store.FinishPublish(ctx, name, now, latest, problem)
			if err != nil && ctx.Err() == nil {
				s.Log.Error("Could not record publish result", "target", t.ID, "error", err)
			}
			results <- err
		}()
	}
	if jobs == 0 {
		return next, nil
	}
	// A change committed during upload may have already woken the loop.
	if due := now.Add(10 * time.Second); next.IsZero() || due.Before(next) {
		next = due
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	var errs []error
	for range jobs {
		select {
		case err := <-results:
			errs = append(errs, err)
		case <-timer.C:
			return next, errors.Join(errs...)
		case <-ctx.Done():
			return next, ctx.Err()
		}
	}
	return next, errors.Join(errs...)
}

func (s *Service) upload(ctx context.Context, t domain.PublishTarget) error {
	tree, err := s.Renderer.Render(ctx)
	if err != nil {
		s.Log.Error("Could not render the status page", "target", t.ID, "error", err)
		return errors.New("could not render the status page")
	}
	files, err := readFiles(tree)
	if err != nil {
		return err
	}
	e, ok := targets.Providers.Lookup(t.Kind)
	if !ok {
		return &domain.UnknownKindError{Field: "kind", What: "publish target", Kind: t.Kind}
	}
	var secret string
	if e.Has("credential") {
		if t.SecretName == "" || s.Secrets == nil {
			return errors.New("set secretName to the stored secret that holds the credential")
		}
		if slices.Contains(core.GeneratedSecrets, t.SecretName) {
			return fmt.Errorf("%s belongs to Firstline and can't be sent anywhere", t.SecretName)
		}
		secret, err = s.Secrets.Secret(ctx, t.SecretName)
		if err != nil {
			return fmt.Errorf("read the stored secret %s: %w", t.SecretName, err)
		}
		if secret == "" {
			return fmt.Errorf("there's no stored secret called %s", t.SecretName)
		}
	}
	return integration.Conceal(e.Provider.Upload(ctx, integration.NewRuntime(s.client, s.Clock, s.Log), t, files, secret), credentials(secret)...)
}

// credentials are the secret and, when it holds several values, each of them.
func credentials(secret string) []string {
	out := []string{secret}
	var several map[string]any
	_ = json.Unmarshal([]byte(secret), &several) // a single one isn't an object
	for _, v := range several {
		if text, ok := v.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

func readFiles(tree fs.FS) (targets.Files, error) {
	files := targets.Files{}
	err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !targets.ValidPath(name) || !d.Type().IsRegular() {
			return errors.New("invalid snapshot file")
		}
		files[name], err = fs.ReadFile(tree, name)
		return err
	})
	if err != nil {
		return nil, errors.New("could not read the rendered status page")
	}
	return files, nil
}
