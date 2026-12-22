// Package netdata receives alarms from the Netdata agent on each host.
package netdata

import (
	"cmp"
	"context"
	_ "embed"
	"strings"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

// Sender goes at the end of health_alarm_notify.conf, with the source's address filled in.
// Netdata sends each alert once, so curl retries while Firstline
// restarts.
const Sender = `SEND_CUSTOM="YES"
DEFAULT_RECIPIENT_CUSTOM="firstline"
custom_sender() {
    curl --fail --silent --show-error --max-time 10 \
        --retry 5 --retry-max-time 60 --retry-connrefused \
        --data-urlencode "host=$host" --data-urlencode "chart=$chart" \
        --data-urlencode "name=$name" --data-urlencode "status=$status" \
        --data-urlencode "when=$when" --data-urlencode "info=$info" \
        --data-urlencode "goto_url=$goto_url" --data-urlencode "alarm_id=$alarm_id" \
        {{address|shell}}
}`

func parse(_ context.Context, r sources.Request) ([]sources.Signal, error) {
	p, err := sources.Fields(r.Body)
	if err != nil {
		return nil, err
	}
	field := func(names ...string) string {
		for _, k := range names {
			if v := sources.Scalar(p[k]); v != "" {
				return v
			}
		}
		return ""
	}
	host, chart, alarm := field("host", "hostname", "node"), field("chart"), field("name", "alarm", "alert")
	key := field("alarm_id", "alert_id", "id")
	if host != "" && chart != "" && alarm != "" {
		key = host + "/" + chart + "/" + alarm
	}
	if key == "" {
		return nil, integration.Invalid("alarm", "expected host, chart and alarm name or an alert ID")
	}
	sig := sources.Signal{ExternalKey: key, Name: cmp.Or(alarm, key), Summary: field("info", "message", "summary"), URL: field("goto_url", "alert_url", "url"),
		Labels: map[string]string{"host": host, "chart": chart, "alarm": alarm}}
	switch strings.ToUpper(field("status", "severity")) {
	case "CRITICAL":
		sig.State = sources.Firing
	case "WARNING":
		sig.State, sig.Impact = sources.Firing, sources.Degraded
	case "CLEAR":
		sig.State = sources.OK
	case "REMOVED", "UNDEFINED", "UNINITIALIZED":
		sig.State = sources.Unknown
	default:
		return nil, integration.Invalid("status", "expected a Netdata alarm status")
	}
	sig.OccurredAt, err = sources.Time(field("when", "date", "timestamp", "time"))
	if err != nil {
		return nil, err
	}
	return []sources.Signal{sig}, nil
}

//go:embed testdata/netdata.form
var example []byte

func Definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "netdata", Name: "Netdata", Description: "Alarms about disks, memory and everything else on a host.", Docs: "internal/ingest/README.md#netdata",
			Display: integration.Display{NameHelp: "One source can serve all your hosts.", Guide: &integration.Guide{
				Steps: []integration.Step{
					{
						Say:  "On each host that runs Netdata, open its notification settings. This command finds the right file.",
						Code: &integration.Code{Label: "Open the file", Text: "cd /etc/netdata && sudo ./edit-config health_alarm_notify.conf"},
					},
					{
						Say:  "Paste this at the very end of the file and save it.",
						Code: &integration.Code{Label: "End of health_alarm_notify.conf", Text: Sender},
					},
				},
				Test: integration.Step{
					Say:  "Run this on the host. It sends a warning, a critical and a clear for a check called `test_alarm`, which you can forget afterwards.",
					Code: &integration.Code{Label: "Send a test", Text: `sudo su -s /bin/bash netdata -c "/usr/libexec/netdata/plugins.d/alarm-notify.sh test"`},
				},
				Notes: []integration.Step{
					{Say: "If Netdata was installed as a static build, both paths start with `/opt/netdata`."},
					{Say: "Netdata Cloud's own webhook doesn't work here, because its alerts don't say which host they're from."},
				},
			}},
		},
		Parse:   parse,
		Example: example,
	}
}
