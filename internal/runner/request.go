package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// request sends one of Firstline's named requests. Whatever goes wrong before that starts with
// DidNotRun, because the server takes everything else as sent.
func (h host) request(ctx context.Context, call runnerproto.Call) (output string, failed bool) {
	refused := func(why string) (string, bool) { return runnerproto.NotRun(why), true }
	c, err := loadConfig(h.configFile)
	if err != nil {
		return refused("this host's runner configuration is invalid, and the runner's log says why")
	}
	var r exchange.Request
	d := json.NewDecoder(bytes.NewReader(call.Args))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil {
		return refused("this runner doesn't know that kind of request. It may be too old")
	}
	if len(call.Values) > 0 && ctx.Value(secureSession{}) != true {
		return refused("this runner isn't connected over HTTPS or loopback, which secrets need")
	}
	if call.Values == nil {
		call.Values = map[string]string{} // so that a secret without a value is noticed
	}
	p, err := r.Fill(call.Values)
	if err != nil {
		return refused(err.Error())
	}
	if !slices.Equal(p.Secrets, r.Secrets) || len(call.Values) != len(r.Secrets) {
		return refused("the secrets aren't the ones the request names")
	}
	origin, err := exchange.Origin(p.Address)
	if err != nil {
		return refused(err.Error())
	}
	if !slices.Contains(c.requests(), origin) {
		return refused(origin + " isn't under requests in this host's runner.yaml")
	}
	if r.Read != nil {
		// An app report: the answer is read here, and only the problems leave the host.
		res, err := r.SendReport(ctx, call.Values, outbound.Options{NoLocalNames: true})
		if err != nil {
			return refused(err.Error())
		}
		return fitReport(res, call.Values), res.Problem != ""
	}
	res, err := r.Send(ctx, call.Values, outbound.Options{NoLocalNames: true})
	if errors.Is(err, exchange.ErrLost) {
		return err.Error(), true
	}
	if err != nil {
		return refused(err.Error())
	}
	if len(res.Missing) > 0 {
		res.Output += "\nNo match for " + strings.Join(res.Missing, ", ")
	}
	return res.Output, res.Failed
}

// fitReport marshals what a monitor's ask came to, masked the way it will travel, and takes
// problems off the end until what the runner sends back fits runnerproto.MaxOutput, counting
// them in LeftOut. Each value is masked by itself, through redact.JSON: over the whole text,
// a text that ends like the start of a credential swallows the quotes after it and breaks
// the JSON. What redact.JSON writes, Secrets leaves alone, so the masking execute.go applies
// afterwards changes nothing more, and what fits here fits there too.
func fitReport(res exchange.ReportAnswer, values map[string]string) string {
	exact := redact.Spellings(slices.Collect(maps.Values(values))...)
	for {
		raw, _ := json.Marshal(res)
		masked, err := redact.JSON(raw)
		if err != nil {
			return string(raw) // marshaled JSON is always valid; Sanitize truncates what remains
		}
		out := exact.Mask(masked)
		if len(out) <= runnerproto.MaxOutput {
			return out
		}
		if res.Report == nil || len(res.Report.Problems) == 0 {
			return out // nothing left to take off; Sanitize truncates what remains
		}
		res.Report.Problems = res.Report.Problems[:len(res.Report.Problems)-1]
		res.Report.LeftOut++
	}
}
