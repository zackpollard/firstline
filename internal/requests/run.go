package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
)

func (a Answer) limit() int {
	if a.Limit > 0 {
		return a.Limit
	}
	return 20
}

// Clean decoded strings as well as the resulting JSON. Quoting a string again
// can otherwise disguise an already escaped credential.
func (a Answer) clean(value any, exact redact.Exact) any {
	switch v := value.(type) {
	case string:
		return exact.Mask(v)
	case []any:
		items := make([]any, min(a.limit(), len(v)))
		for i := range items {
			items[i] = a.clean(v[i], exact)
		}
		return items
	case map[string]any:
		fields := make(map[string]any, len(v))
		for k, x := range v {
			fields[exact.Mask(k)] = a.clean(x, exact)
		}
		return fields
	}
	return value
}

func (a Answer) selectFields(body string, exact redact.Exact) (string, []string) {
	var root any
	d := json.NewDecoder(strings.NewReader(body))
	d.UseNumber()
	if !json.Valid([]byte(body)) || d.Decode(&root) != nil {
		return "The answer wasn't valid JSON.", nil
	}
	missing := []string{}
	result := map[string]any{}
	for _, field := range a.Fields {
		items := matches(nil, root, strings.Split(field.Path, "."), a.limit())
		if len(items) == 0 {
			missing = append(missing, field.Name)
		} else if strings.Contains("."+field.Path+".", ".*.") {
			result[field.Name] = a.clean(items, exact)
		} else {
			result[field.Name] = a.clean(items[0], exact)
		}
	}
	b, _ := json.Marshal(result)
	return string(b) + "\nOther fields left out.", missing
}

// matches adds what a path leads to, up to a limit. Only whole matches count towards it, because
// an item may lack the rest of the path.
func matches(found []any, value any, path []string, limit int) []any {
	if len(path) == 0 {
		return append(found, value)
	}
	switch v := value.(type) {
	case map[string]any:
		if x, ok := v[path[0]]; ok && path[0] != "*" {
			return matches(found, x, path[1:], limit)
		}
	case []any:
		if path[0] != "*" {
			if i, err := strconv.Atoi(path[0]); err == nil && i >= 0 && i < len(v) {
				return matches(found, v[i], path[1:], limit)
			}
			return found
		}
		for _, x := range v {
			if len(found) >= limit {
				break
			}
			found = matches(found, x, path[1:], limit)
		}
	}
	return found
}

type RequestResult struct {
	Output  string   `json:"output"`
	Missing []string `json:"missing,omitempty"`
	Failed  bool     `json:"failed,omitempty"`
}

// ErrChanged means that nothing was sent.
var ErrChanged = errors.New("the request's settings changed. Try again")

// Try runs a saved request once for an admin, who has to have seen the latest settings.
func (s Service) Try(ctx context.Context, by domain.Actor, call, name, revision string, args map[string]string) (RequestResult, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return RequestResult{}, errors.New("could not load the request")
	}
	if revision != v.Revision {
		return RequestResult{}, errors.New("the settings changed. Reload before trying it")
	}
	return s.run(ctx, by, call, name, v.Versions[name], args, nil)
}

// run sends a request as it was at a version. ready is asked once more right before it's sent.
func (s Service) run(ctx context.Context, by domain.Actor, call, name, version string, args map[string]string, ready func(context.Context) error) (RequestResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res RequestResult
	v, err := s.Load(ctx)
	if err != nil {
		return res, errors.New("could not load the request")
	}
	if version == "" || version != v.Versions[name] {
		return res, ErrChanged
	}
	for _, r := range v.Requests {
		if r.Name != name {
			continue
		}
		if args == nil {
			args = map[string]string{}
		}
		p, err := v.plan(r, args, nil)
		if err != nil {
			return res, err
		}
		values := map[string]string{}
		opened := map[string]*openStore{}
		for _, n := range p.names {
			if err := s.DB.AppendAudit(ctx, by, "secret.use", "secret", n, n, map[string]string{"call": call, "request": name}); err != nil {
				return res, errors.New("could not record secret use")
			}
			sec, _ := v.secret(n)
			var value string
			if sec.Store != "" {
				if value, err = s.fetch(ctx, v, opened, sec.Store, sec.Key); err != nil {
					return res, err
				}
			} else if value, err = s.Secrets.Secret(ctx, n); err != nil || value == "" {
				return res, fmt.Errorf("could not read secret %s", n)
			}
			if utf8.RuneCountInString(strings.TrimSpace(value)) < 8 {
				return res, fmt.Errorf("secret %s needs at least 8 characters because masking a shorter value would hide ordinary text", n)
			}
			values[n] = value
		}
		// Reading a store can take seconds, and somebody may have stepped in meanwhile.
		now, err := s.Load(ctx)
		if err != nil {
			return res, errors.New("could not load the request")
		}
		if now.Versions[name] != version {
			return res, ErrChanged
		}
		if ready != nil {
			if err := ready(ctx); err != nil {
				return res, err
			}
		}
		return v.send(ctx, r, args, values)
	}
	return res, domain.ErrNotFound
}

var ErrLost = errors.New("the answer was lost. The request may have run. Check before repeating it")

func (v Settings) send(ctx context.Context, r Request, args, values map[string]string) (RequestResult, error) {
	var res RequestResult
	p, err := v.plan(r, args, values)
	if err != nil {
		return res, err
	}
	exact := redact.Spellings(slices.Collect(maps.Values(values))...)
	req, err := http.NewRequestWithContext(ctx, r.Method, p.address, strings.NewReader(p.body))
	if err != nil {
		return res, errors.New("could not prepare the request")
	}
	req.GetBody = nil
	if p.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, h := range p.headers {
		req.Header.Set(k, h)
	}
	client := outbound.Client(outbound.Options{Timeout: 20 * time.Second, NoRedirects: true, Once: true})
	defer client.CloseIdleConnections()
	start := time.Now()
	// RoundTrip returns even a malformed redirect without parsing its Location.
	resp, err := client.Transport.RoundTrip(req)
	if err != nil {
		return res, ErrLost
	}
	defer resp.Body.Close()
	var text string
	if resp.StatusCode == http.StatusSwitchingProtocols {
		// The connection is ours from here on, and no deadline ends a read from it.
		text = "The app switched to another protocol, so there's no answer to read."
		res.Failed = true
	} else if r.Answer.Text || len(r.Answer.Fields) > 0 {
		const limit = 1 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
		switch {
		case err != nil:
			text = "The answer was lost. Check before repeating the request."
			res.Failed = true
		case len(data) == limit && resp.ContentLength != limit:
			text = "The answer was too large to show."
		case r.Answer.Text:
			text = redact.StoredText(exact.Mask(string(data)))
			if exact.Contains(text) {
				text = "The answer was dropped because it still contained a secret."
			}
			if len(text) > 4096 {
				text = strings.ToValidUTF8(text[:4096], "")
			}
		default:
			text, res.Missing = r.Answer.selectFields(string(data), exact)
		}
	}
	res.Failed = res.Failed || resp.StatusCode >= 400
	res.Output = strings.TrimSpace(fmt.Sprintf("HTTP %d in %d ms\n%s", resp.StatusCode, time.Since(start).Milliseconds(), text))
	res.Output = redact.StoredText(exact.Mask(res.Output))
	for i, name := range res.Missing {
		res.Missing[i] = exact.Mask(name)
	}
	if exact.Contains(res.Output) {
		res.Output = "The answer was dropped because it still contained a secret."
		res.Missing = nil
	}
	return res, nil
}

// Call runs a recorded call, unless ready has an error right before it's sent.
func (s Service) Call(ctx context.Context, c domain.ToolCall, ready func(context.Context) error) (core.RunnerResult, error) {
	var args map[string]string
	if err := json.Unmarshal(c.Args, &args); err != nil {
		return core.RunnerResult{NotSent: true}, errors.New("could not read the arguments")
	}
	version := args["_version"]
	delete(args, "_version")
	delete(args, "_request")
	res, err := s.run(ctx, c.Actor, c.ID, strings.TrimPrefix(c.Tool, "request_"), version, args, ready)
	return core.RunnerResult{Output: res.Output, IsError: res.Failed, NotSent: err != nil && !errors.Is(err, ErrLost)}, err
}
