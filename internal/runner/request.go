package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/outbound"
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
