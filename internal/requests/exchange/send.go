package exchange

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
)

// Limit is how long an app has to answer.
const Limit = 20 * time.Second

// Answered starts the output of every request that got an answer.
const Answered = "HTTP "

const dropped = "The answer was dropped because it still contained a secret."

// ErrLost means that the request may have reached the app. After any other error nothing was sent.
var ErrLost = errors.New("the answer was lost. The request may have run. Check before repeating it")

// Result is what may be seen of an answer.
type Result struct {
	Output  string
	Missing []string
	Failed  bool
}

// Send sends the request once. What comes back holds none of the values, however the app spells them.
func (r Request) Send(ctx context.Context, values map[string]string, rules outbound.Options) (Result, error) {
	var res Result
	if values == nil {
		values = map[string]string{}
	}
	p, err := r.Fill(values)
	if err != nil {
		return res, err
	}
	exact := redact.Spellings(slices.Collect(maps.Values(values))...)
	ctx, cancel := context.WithTimeout(ctx, Limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, p.Address, strings.NewReader(p.Body))
	if err != nil {
		return res, errors.New("could not prepare the request")
	}
	req.GetBody = nil
	if p.Body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, h := range p.Headers {
		req.Header.Set(k, h)
	}
	rules.Timeout, rules.NoRedirects, rules.Once = Limit, true, true
	client := outbound.Client(rules)
	defer client.CloseIdleConnections()
	start := time.Now()
	// RoundTrip returns even a malformed redirect without parsing its Location.
	resp, err := client.Transport.RoundTrip(req)
	if errors.Is(err, outbound.ErrLocal) {
		return res, outbound.ErrLocal
	}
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
				text = dropped
			}
			if len(text) > 4096 {
				text = strings.ToValidUTF8(text[:4096], "")
			}
		default:
			text, res.Missing = r.Answer.pick(string(data), exact)
		}
	}
	res.Failed = res.Failed || resp.StatusCode >= 400
	status := fmt.Sprintf(Answered+"%d in %d ms", resp.StatusCode, time.Since(start).Milliseconds())
	res.Output = redact.StoredText(exact.Mask(strings.TrimSpace(status + "\n" + text)))
	for i, name := range res.Missing {
		res.Missing[i] = exact.Mask(name)
	}
	if exact.Contains(res.Output) {
		res.Output = exact.Mask(status) + "\n" + dropped
		res.Missing = nil
	}
	return res, nil
}
