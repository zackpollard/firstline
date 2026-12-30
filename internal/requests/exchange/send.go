package exchange

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
)

// Limit is how long an app has to answer.
const Limit = 20 * time.Second

// Answered starts the output of every request that got an answer.
const Answered = "HTTP "

const dropped = "The answer was dropped because it still contained a secret."

// droppedText replaces the text of a problem that still holds a secret after masking.
const droppedText = "The text was dropped because it still contained a secret."

// ErrLost means that the request may have reached the app. After any other error nothing was sent.
var ErrLost = errors.New("the answer was lost. The request may have run. Check before repeating it")

// ErrWaitEnded means the wait for the answer ended because somebody cancelled it, as when
// the runner stops, not because the app took too long. The caller says nobody could ask.
var ErrWaitEnded = errors.New("the wait ended before the app's time was up")

// Result is what may be seen of an answer.
type Result struct {
	Output  string
	Missing []string
	Failed  bool
}

// ReportAnswer is what came of sending a request that reads an app report. A runner sends it
// back as JSON; the field names are chosen to survive the masking it passes through on its way,
// and they are shorter than 8 characters, the shortest secret that's masked, so no secret's
// value can be a field's name.
type ReportAnswer struct {
	Report    *appreport.Report `json:"report,omitempty"`
	Problem   string            `json:"problem,omitempty"` // why there's no report: the status, the size, the wait or the reading
	LatencyMS int64             `json:"ms,omitempty"`
}

// answerLimit is how much of an answer is read: 1 MiB, and one more byte to notice an excess.
const answerLimit = 1<<20 + 1

// SendReport sends the request once and reads the answer as an app report, where it arrives.
// The body is decoded as it came and each value that ends up in a text or a link is masked
// there, and every text and link once more after decoding, so a secret never leaves the host
// it arrived on. A status outside ExpectStatus, an answer over
// 1 MiB, or one that can't be read is a Problem, not an error. The problem is masked too: an
// error can quote what the app sent.
func (r Request) SendReport(ctx context.Context, values map[string]string, rules outbound.Options) (res ReportAnswer, err error) {
	if values == nil {
		values = map[string]string{}
	}
	p, err := r.Fill(values)
	if err != nil {
		return res, err
	}
	exact := redact.Spellings(slices.Collect(maps.Values(values))...)
	defer func() { res.Problem = exact.Mask(res.Problem) }()
	timeout := Limit
	if r.TimeoutSeconds > 0 {
		timeout = time.Duration(r.TimeoutSeconds) * time.Second
	}
	// The app's own timer is derived from the caller's context, which is kept apart, so
	// that an end of the wait can be told to be the caller's own and not the app's time.
	appCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(appCtx, r.Method, p.Address, strings.NewReader(p.Body))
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
	rules.Timeout, rules.NoRedirects, rules.Once = timeout, true, true
	client := outbound.Client(rules)
	defer client.CloseIdleConnections()
	start := time.Now()
	resp, err := client.Transport.RoundTrip(req)
	// The latency is never more than the timeout: the timer can be noticed a
	// millisecond late, and the server refuses more than the app's whole time.
	res.LatencyMS = min(time.Since(start).Milliseconds(), timeout.Milliseconds())
	if err != nil {
		if errors.Is(err, outbound.ErrLocal) {
			// As in Send: a name that leads back to this host is not the app's fault.
			return res, outbound.ErrLocal
		}
		if ctx.Err() != nil {
			// The caller's own wait ended, canceled or by its deadline. That is not the
			// app's time, whenever it came.
			return res, ErrWaitEnded
		}
		res.Problem = answerProblem(err, appCtx, timeout)
		return res, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		res.Problem = "it switched to another protocol, so there's no answer to read"
		return res, nil
	}
	if !r.StatusAccepted(resp.StatusCode) {
		res.Problem = fmt.Sprintf("it answered HTTP %d", resp.StatusCode)
		return res, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, answerLimit))
	// The time it took includes the body, not only the headers, and is never more
	// than the timeout.
	res.LatencyMS = min(time.Since(start).Milliseconds(), timeout.Milliseconds())
	if err != nil {
		if ctx.Err() != nil {
			// The caller's own wait ended, canceled or by its deadline. Not the app's time.
			return res, ErrWaitEnded
		}
		switch {
		case errors.Is(appCtx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
			// The headers came, then nothing: the app had its whole time and stalled.
			res.Problem = fmt.Sprintf("it didn't answer within %d seconds", int64(timeout/time.Second))
		default:
			res.Problem = "its answer was lost on the way"
		}
		return res, nil
	}
	if len(data) >= answerLimit {
		res.Problem = "its answer is larger than 1 MB"
		return res, nil
	}
	// The body is decoded as it came, and each value that ends up in a text or a link is
	// masked there: masking the raw body could break the JSON or hide a field's name.
	report, err := appreport.Read(data, *r.Read, exact.Mask)
	if err != nil {
		res.Problem = "its answer can't be read: " + err.Error()
		return res, nil
	}
	// Once more after decoding: quoting a string again can disguise an escaped credential.
	for i := range report.Problems {
		problem := &report.Problems[i]
		problem.Text = exact.Mask(problem.Text)
		if exact.Contains(problem.Text) {
			problem.Text = droppedText
		}
		problem.Link = exact.Mask(problem.Link)
		if exact.Contains(problem.Link) {
			problem.Link = ""
		}
	}
	res.Report = &report
	return res, nil
}

// answerProblem puts what kept the app from answering into words, as the web check does.
// It never quotes the error itself: Go's errors repeat what the app sent, secrets and all.
func answerProblem(err error, ctx context.Context, timeout time.Duration) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("it didn't answer within %d seconds", int64(timeout/time.Second))
	}
	var slow net.Error
	if errors.As(err, &slow) && slow.Timeout() {
		return fmt.Sprintf("it didn't answer within %d seconds", int64(timeout/time.Second))
	}
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsNotFound {
		return "its name wasn't found"
	}
	var op *net.OpError
	if errors.As(err, &op) && errors.Is(op.Err, syscall.ECONNREFUSED) {
		return "it refused the connection"
	}
	// The rest says too much: a malformed status line quotes the app's answer, and the
	// outer url.Error repeats the whole address, which may hold a token.
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err
	}
	if strings.Contains(err.Error(), "malformed HTTP") || strings.Contains(err.Error(), "HTTP/1.x transport") {
		return "its answer isn't valid HTTP"
	}
	return "the connection failed"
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
