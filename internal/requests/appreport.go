package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// monitorRequest finds the request a monitor names and says why it can't be used, if it can't.
// The class and the arguments are checked here and again in Usable, so a monitor that was
// saved before its request changed is refused when it's asked, not only when it's saved.
func (v Settings) monitorRequest(m domain.Monitor) (Request, string) {
	name := m.Config.Request
	i := slices.IndexFunc(v.Requests, func(r Request) bool { return r.Name == name })
	if i < 0 {
		return Request{}, "there's no request called " + name
	}
	r := v.Requests[i]
	if why := ForMonitor(r); why != "" {
		return Request{}, why
	}
	return r, ""
}

// ForMonitor says why a request can't back a monitor, or nothing: its class or its arguments.
func ForMonitor(r Request) string {
	if r.Class == domain.ClassWrite {
		return "the request " + r.Name + " has the class write, and a monitor only reads"
	}
	if len(r.Args) > 0 {
		return "the request " + r.Name + " has arguments, and a monitor can't fill them in"
	}
	return ""
}

// UsableRequests says which of the settings' requests a monitor can use, by name. A config file
// apply compares it with the state after the apply: a monitor that's on fails the apply only
// when the apply takes its usable request away.
func (v Settings) UsableRequests() map[string]bool {
	out := map[string]bool{}
	for _, r := range v.Requests {
		out[r.Name] = ForMonitor(r) == ""
	}
	return out
}

// Usable says why a monitor can't use the request it names, as a domain.Invalid for config.request.
func (s Service) Usable(ctx context.Context, m domain.Monitor) error {
	if m.Kind != domain.MonitorApp || m.Config.Request == "" {
		return nil
	}
	v, err := s.Load(ctx)
	if err != nil {
		return err
	}
	if _, why := v.monitorRequest(m); why != "" {
		return domain.Invalid("config.request", "%s", why)
	}
	return nil
}

// MonitorProblems returns why each app monitor can't use its request, by monitor name.
// A config file apply uses it to judge the state once the whole file is applied.
func (s Service) MonitorProblems(ctx context.Context) (map[string]string, error) {
	monitors, err := s.DB.Monitors(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.Load(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, m := range monitors {
		if m.Kind != domain.MonitorApp || m.Config.Request == "" {
			continue
		}
		if _, why := v.monitorRequest(m); why != "" {
			out[m.Name] = why
		}
	}
	return out, nil
}

// Ask sends the monitor's named request and reads the answer as an app report, where it arrives:
// on the server, or on the runner the request names, so that only the problems leave the host.
// The caller's own context ending comes back as its own error; anything else that keeps the
// request from being asked is NotAsked, in words that say what happened.
func (s Service) Ask(ctx context.Context, m domain.Monitor) (core.AppAnswer, error) {
	return s.askAnswer(ctx, m, nil)
}

// TryAsk asks once for the console's try, before the monitor is saved. Unlike Ask, the use of
// the request's secrets is recorded in the audit log, as trying a request records it: no saved
// monitor allows the call. call names the try in the audit entries.
func (s Service) TryAsk(ctx context.Context, by domain.Actor, call string, m domain.Monitor) (core.AppAnswer, error) {
	return s.askAnswer(ctx, m, &askAudit{by: by, call: call})
}

// askAudit is who tries a monitor before it's saved, and the call that names the try in the
// audit log. A scheduled ask has none: saving the monitor allows its calls, so they record
// no secret use.
type askAudit struct {
	by   domain.Actor
	call string
}

func (s Service) askAnswer(ctx context.Context, m domain.Monitor, audit *askAudit) (core.AppAnswer, error) {
	answer, err := s.ask(ctx, m, audit)
	if err == nil {
		return answer, nil
	}
	if ctx.Err() != nil {
		return core.AppAnswer{}, ctx.Err()
	}
	return core.AppAnswer{NotAsked: err.Error()}, nil
}

func (s Service) ask(ctx context.Context, m domain.Monitor, audit *askAudit) (core.AppAnswer, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return core.AppAnswer{}, errors.New("could not load the request")
	}
	r, why := v.monitorRequest(m)
	if why != "" {
		return core.AppAnswer{NotAsked: why}, nil
	}
	if v.Plugins[r.Name].Paused {
		return core.AppAnswer{}, Stopped("the plugin that brought its request is switched off") // before its secrets are read for nothing
	}
	out, _, err := v.plan(r, nil)
	if err != nil {
		return core.AppAnswer{}, err
	}
	out.Read = (*appreport.Rules)(m.Config.Read)
	out.Newer = out.Read != nil && out.Read.Newer()
	out.ExpectStatus = m.Config.ExpectStatus
	out.TimeoutSeconds = m.TimeoutSeconds
	o := Order{By: domain.System, Name: r.Name, Version: v.Version(r.Name)}
	if audit != nil {
		// The replica with the runner records the secret use for the actor who tries.
		o.By = audit.by
		o.AuditSecrets = true
	}
	if r.Runner != "" {
		return s.askThroughRunner(ctx, v, r, out, o, m, audit)
	}
	return s.askFromServer(ctx, v, out, o, audit)
}

// askFromServer sends the request from this replica and reads the report here.
func (s Service) askFromServer(ctx context.Context, v Settings, out exchange.Request, o Order, audit *askAudit) (core.AppAnswer, error) {
	var values map[string]string
	var err error
	if audit != nil {
		// A try records each use of a secret, as trying a request does, within the same time
		// the saved monitor's ask gives them.
		values, err = s.valuesWithinBudget(ctx, audit.by, v, out.Secrets, map[string]string{"call": audit.call, "request": o.Name})
	} else {
		values, err = s.readValues(ctx, v, out.Secrets)
	}
	if err != nil {
		return core.AppAnswer{}, err
	}
	// Reading a store can take seconds, and somebody may have stepped in meanwhile.
	if err := s.Unchanged(ctx, o); err != nil {
		return core.AppAnswer{}, err
	}
	res, err := out.SendReport(ctx, values, outbound.Options{})
	if err != nil {
		return core.AppAnswer{}, err
	}
	answer := core.AppAnswer{LatencyMS: res.LatencyMS}
	if res.Problem != "" {
		answer.Problem = res.Problem
	} else {
		answer.Report = res.Report
	}
	return answer, nil
}

// runnerReportTime is how long a monitor's ask may take from being queued for its runner:
// the app's own time, and what an app report needs beside it.
func runnerReportTime(m domain.Monitor) time.Duration {
	return time.Duration(m.TimeoutSeconds)*time.Second + core.AppReportOverhead
}

// askThroughRunner queues the request for its runner, as through does, so that it also works
// when another replica has the runner. No tool call belongs to it, like a trial's.
func (s Service) askThroughRunner(ctx context.Context, v Settings, r Request, out exchange.Request, o Order, m domain.Monitor, audit *askAudit) (core.AppAnswer, error) {
	runner, err := s.Reach(ctx, v, r)
	if err != nil {
		var stopped Stopped
		if errors.As(err, &stopped) {
			return core.AppAnswer{}, stopped
		}
		return core.AppAnswer{}, errors.New("could not load the request")
	}
	// The rules and the limits go with the order, so the replica with the runner adds them
	// to the request it builds there.
	o.Read = out.Read
	o.ExpectStatus = out.ExpectStatus
	o.TimeoutSeconds = out.TimeoutSeconds
	if out.Newer {
		o.Version, o.NewerVersion = "", o.Version
	} else {
		o.Version, o.ReportVersion = "", o.Version
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return core.AppAnswer{}, err
	}
	if len(raw) > runnerproto.MaxArgs {
		return core.AppAnswer{NotAsked: "the request is too long to send to a runner"}, nil
	}
	call := id.New("app")
	if audit != nil {
		// The try's own call names it in the audit log, as trying a request does.
		call = audit.call
	}
	wait := runnerReportTime(m)
	// The caller's own deadline comes first — a try waits 50 seconds at most. When the
	// runner's side couldn't finish a second before it, give the app what's left after the
	// way there and back — under this condition always less than its own setting — and the
	// call a deadline just before the caller's own, so the runner's side says which it was:
	// busy, or the app needs longer. The wait for the answer still ends with the caller's
	// own context, so a try that ends first without a word from the runner is seen as such
	// below, and not read as the app being slow.
	if deadline, ok := ctx.Deadline(); ok {
		if left := time.Until(deadline); left < wait+time.Second {
			appTime := left - core.AppReportOverhead - time.Second
			if appTime < time.Second {
				appTime = time.Second
			}
			o.TimeoutSeconds = int64(appTime / time.Second)
			if raw, err = json.Marshal(o); err != nil {
				return core.AppAnswer{}, err
			}
			wait = appTime + core.AppReportOverhead
		}
	}
	askCtx, cancel := context.WithTimeout(ctx, wait+5*time.Second)
	defer cancel()
	result, err := s.Runners.Call(askCtx, runner.ID, call, runnerproto.RequestTool, raw, wait)
	// The answer is cleared afterwards, like a trial's: only the problems are kept.
	if dropErr := s.DB.DropToolCallRunnerOutput(context.WithoutCancel(askCtx), call); dropErr != nil {
		s.Log.Warn("Could not clear a runner's answer", "call", call, "error", dropErr)
	}
	if err != nil {
		var stopped Stopped
		if errors.As(err, &stopped) {
			return core.AppAnswer{}, stopped
		}
		// The caller's own deadline passed before the runner answered. The app wasn't asked
		// too slowly; the runner was busy or gone, and the try says so instead of blaming
		// the app. The browser going away is the caller's own error, given back as it is.
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return core.AppAnswer{}, ctx.Err()
			}
			return core.AppAnswer{NotAsked: "the runner " + r.Runner + " didn't answer in time. It may be busy, or the app needs longer"}, nil
		}
		// A call that was sent but never answered ends in a context error from giveUp,
		// with NotSent false; a call that was never sent has NotSent true.
		if result.NotSent || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return core.AppAnswer{}, errors.New("the runner " + r.Runner + " went away before it answered")
		}
		return core.AppAnswer{}, err
	}
	// A call the hub refused before it reached the runner has its words in the result too,
	// read the same way as the runner's own.
	return fromRunnerReport(result)
}

// fromRunnerReport reads what a runner sent back for a monitor's ask: a report as JSON,
// or the words of a refusal, which is NotAsked rather than a Problem. A runner isn't
// trusted: the report is checked here before it's used, and anything wrong with it is
// NotAsked, never a bare error.
func fromRunnerReport(out core.RunnerResult) (core.AppAnswer, error) {
	if why, ok := strings.CutPrefix(out.Output, runnerproto.DidNotRun); ok {
		// Both forms of a refusal go one way: the front is cut off, the rest is put on
		// one line, masked as it's stored, cut to MaxText and trimmed of spaces and the
		// dot. One with nothing left says the runner didn't say why, so an empty refusal
		// is never mistaken for a good look.
		why = strings.TrimPrefix(why, ", because ")
		why = strings.TrimPrefix(why, ". ")
		why = oneLine(why)
		why = cutReportText(redact.StoredText(why))
		why = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(why), "."))
		if why == "" {
			why = "the runner didn't say why"
		}
		return core.AppAnswer{NotAsked: why}, nil
	}
	var res exchange.ReportAnswer
	dec := json.NewDecoder(strings.NewReader(out.Output))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&res); err != nil {
		return core.AppAnswer{NotAsked: "the runner's answer can't be read"}, nil //nolint:nilerr // an unreadable answer is NotAsked
	}
	// Nothing may follow the JSON value.
	var rest json.RawMessage
	if err := dec.Decode(&rest); err != io.EOF {
		return core.AppAnswer{NotAsked: "the runner's answer can't be read"}, nil //nolint:nilerr // data after the answer is NotAsked
	}
	if why := checkReportAnswer(&res); why != "" {
		return core.AppAnswer{NotAsked: "the runner's answer can't be read"}, nil //nolint:nilerr // an invalid answer is NotAsked
	}
	answer := core.AppAnswer{LatencyMS: res.LatencyMS}
	if res.Problem != "" {
		answer.Problem = res.Problem
	} else {
		answer.Report = res.Report
	}
	return answer, nil
}

// checkReportAnswer validates what a runner sent back before the server uses it, and cuts
// what's too long. It returns a reason the answer can't be used, or empty when it can.
// The rules are those of appreport.Read, applied to a report that arrived as JSON.
func checkReportAnswer(res *exchange.ReportAnswer) string {
	// Exactly one of report and problem is there; {} and null are neither.
	if (res.Report == nil) == (res.Problem == "") {
		return "not exactly one of report and problem"
	}
	// The time is between 0 and 301 seconds: an app report's own time is at most 300,
	// and the runner's timer can be noticed a millisecond late.
	if res.LatencyMS < 0 || res.LatencyMS > 301_000 {
		return "latency out of range"
	}
	if res.Problem != "" {
		// A reason holds no control character and no line or paragraph separator: what a
		// runner sends is shown as it came only when it is fit to show.
		if badRune(res.Problem) {
			return "a problem with a control character"
		}
		// A reason is masked as it's stored and then cut: what's too long is cut, not
		// refused, and masking first keeps a credential that spans the cut whole.
		res.Problem = cutReportText(redact.StoredText(res.Problem))
		// After masking and cutting, an empty reason is no reason at all: the answer
		// is unreadable, not a good look with nothing in it.
		if res.Problem == "" {
			return "an empty problem"
		}
		return ""
	}
	report := res.Report
	if len(report.Problems) > appreport.MaxProblems {
		return "too many problems"
	}
	// Entries is bounded by how many are ever looked at; the other counts can be larger.
	if report.Entries < 0 || report.Entries > appreport.MaxEntries ||
		report.LeftOut < 0 || report.LeftOut > 1_000_000 || report.Unread < 0 || report.Unread > 1_000_000 {
		return "counts out of range"
	}
	seen := make(map[string]bool, len(report.Problems))
	for i := range report.Problems {
		p := &report.Problems[i]
		// Keys are 16 lowercase hex characters and each appears once.
		if len(p.Key) != 16 || !isLowerHex(p.Key) {
			return "bad key"
		}
		if seen[p.Key] {
			return "duplicate key"
		}
		seen[p.Key] = true
		// Texts hold no control character and no line or paragraph separator; what's too
		// long is cut, masked first as it's stored, as appreport.Read cuts a text.
		if badRune(p.Text) {
			return "a text with a control character"
		}
		p.Text = cutReportText(redact.StoredText(p.Text))
		// A problem without a text after masking and cutting makes the answer unreadable.
		if p.Text == "" {
			return "a problem without a text"
		}
		// A link follows the rule appreport has, decided where the report is read:
		// ValidLink. Anything else means no link, not an error.
		if p.Link != "" && !appreport.ValidLink(p.Link) {
			p.Link = ""
		}
	}
	return ""
}

// oneLine puts the words of a refusal on one line, as a check's summary is one.
func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

// cutReportText shortens a text to appreport.MaxText characters with an ellipsis as the
// last, as appreport's own cut does.
func cutReportText(s string) string {
	if utf8.RuneCountInString(s) <= appreport.MaxText {
		return s
	}
	return string([]rune(s)[:appreport.MaxText-1]) + "…"
}

// badRune says whether a text from a runner holds a character that mustn't reach a check
// as it came: a control character, or a line or paragraph separator, which a renderer can
// show as a line break.
func badRune(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	})
}

// isLowerHex says whether s is lowercase hex only, as the key a runner sends is.
func isLowerHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return len(s) > 0
}

// secretReadTime is what reading a request's secrets may take, in all. More is NotAsked:
// the ask mustn't outlast the claim of the run that waits for it.
const secretReadTime = 20 * time.Second

// secretReadBudget is what reading a request's secrets may take in all, and the sentence when
// they take longer. Ask, TryAsk and the runner's two places share it, so a try can't succeed
// where the saved monitor would say that reading the secrets took too long.
func (s Service) secretReadBudget() (time.Duration, string) {
	budget := s.SecretReadTime
	if budget == 0 {
		budget = secretReadTime
	}
	return budget, "reading the secrets took too long"
}

// readValues reads the secrets of a request without recording each use: a monitor's scheduled
// calls are allowed by saving the monitor, which is in the audit log, and an entry each time
// would drown everything else. A trial and the responder's calls record them, in values.
func (s Service) readValues(ctx context.Context, v Settings, names []string) (map[string]string, error) {
	budget, sentence := s.secretReadBudget()
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	values, err := s.readSecrets(ctx, v, names)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New(sentence)
	}
	return values, err
}

// valuesWithinBudget records each use of a secret, as values does, within the same time the
// saved monitor's ask gives them: a try can't succeed where the saved monitor would say that
// reading the secrets took too long.
func (s Service) valuesWithinBudget(ctx context.Context, by domain.Actor, v Settings, names []string, what map[string]string) (map[string]string, error) {
	budget, sentence := s.secretReadBudget()
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	values, err := s.values(ctx, by, v, names, what)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New(sentence)
	}
	return values, err
}

func (s Service) readSecrets(ctx context.Context, v Settings, names []string) (map[string]string, error) {
	values := map[string]string{}
	opened := map[string]*openStore{}
	for _, n := range names {
		sec, _ := v.secret(n)
		var value string
		var err error
		if sec.Store != "" {
			if value, err = s.fetch(ctx, v, opened, sec.Store, sec.Key); err != nil {
				return nil, err
			}
		} else if value, err = s.Secrets.Secret(ctx, n); err != nil || value == "" {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("could not read secret %s", n)
		}
		if utf8.RuneCountInString(strings.TrimSpace(value)) < 8 {
			return nil, fmt.Errorf("secret %s needs at least 8 characters because masking a shorter value would hide ordinary text", n)
		}
		values[n] = value
	}
	return values, nil
}

// ForRunnerReport is ForRunner for a monitor's ask: the same checks, but the rules and the
// limits of the order go into the request, and no secret use is recorded.
func (s Service) ForRunnerReport(ctx context.Context, o Order, call, runner string) ([]byte, map[string]string, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return nil, nil, errors.New("could not load the request")
	}
	r, err := v.at(o)
	if err != nil {
		return nil, nil, err
	}
	if r.Runner != runner {
		return nil, nil, ErrChanged
	}
	if why := ForMonitor(r); why != "" {
		return nil, nil, Stopped(why)
	}
	out, _, err := v.plan(r, o.Args)
	if err != nil {
		return nil, nil, err
	}
	out.Read = o.Read
	out.Newer = out.Read != nil && out.Read.Newer()
	out.ExpectStatus = o.ExpectStatus
	out.TimeoutSeconds = o.TimeoutSeconds
	if _, err := s.Reach(ctx, v, r); err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > runnerproto.MaxArgs {
		return nil, nil, errors.New("the request is too long to send to a runner")
	}
	var values map[string]string
	if o.AuditSecrets {
		// A try before the monitor is saved records the use of the secrets, as trying a
		// request through a runner does, within the same time the saved monitor's ask gives them.
		values, err = s.valuesWithinBudget(ctx, o.By, v, out.Secrets, map[string]string{"call": call, "request": r.Name, "runner": runner})
	} else {
		values, err = s.readValues(ctx, v, out.Secrets)
	}
	if err != nil {
		return nil, nil, err
	}
	for name, value := range values {
		if !runnerproto.ValidValue(value) {
			return nil, nil, fmt.Errorf("secret %s must be text of at most 8192 bytes to go to a runner", name)
		}
	}
	return raw, values, nil
}

// RefuseMonitorsInUse says why saving the catalog would break an app monitor, or empty.
// A monitor loses its request when the request leaves, or becomes write or gets arguments.
func (s Service) RefuseMonitorsInUse(ctx context.Context, old, next Catalog) error {
	monitors, err := s.DB.Monitors(ctx)
	if err != nil {
		return err
	}
	before := indexBy(old.Requests, func(r Request) string { return r.Name })
	after := indexBy(next.Requests, func(r Request) string { return r.Name })
	for _, m := range monitors {
		if m.Kind != domain.MonitorApp || m.Config.Request == "" {
			continue
		}
		name := m.Config.Request
		was, had := before[name]
		now, has := after[name]
		switch {
		case had && !has:
			return domain.Invalid("requests", "%s uses the request %s", m.Name, name)
		case had && has && ForMonitor(was) == "" && ForMonitor(now) != "":
			why := ForMonitor(now)
			why = strings.TrimPrefix(why, "the request "+name+" ")
			return domain.Invalid("requests", "%s uses the request %s: it %s", m.Name, name, why)
		}
	}
	return nil
}

// SaveChecked refuses to save a catalog that would break an app monitor, then saves it.
// The console's catalog edit uses this; a config file apply judges the whole file itself.
func (s Service) SaveChecked(ctx context.Context, by domain.Actor, old Settings, next Catalog) (Catalog, error) {
	if err := s.RefuseMonitorsInUse(ctx, old.Catalog, next); err != nil {
		return Catalog{}, err
	}
	return s.Save(ctx, by, old, next)
}

func indexBy[T any](rows []T, key func(T) string) map[string]T {
	m := map[string]T{}
	for _, row := range rows {
		m[key(row)] = row
	}
	return m
}
