package ingest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// NetdataCustomSender goes at the end of health_alarm_notify.conf, with the example URL
// replaced by the source's. Netdata sends each alert once, so curl retries while Firstline
// restarts.
const NetdataCustomSender = `SEND_CUSTOM="YES"
DEFAULT_RECIPIENT_CUSTOM="firstline"
custom_sender() {
    curl --fail --silent --show-error --max-time 10 \
        --retry 5 --retry-max-time 60 --retry-connrefused \
        --data-urlencode "host=$host" --data-urlencode "chart=$chart" \
        --data-urlencode "name=$name" --data-urlencode "status=$status" \
        --data-urlencode "when=$when" --data-urlencode "info=$info" \
        --data-urlencode "goto_url=$goto_url" --data-urlencode "alarm_id=$alarm_id" \
        'https://firstline.example/ingest/TOKEN'
}`

func netdata(body []byte, _ http.Header, _ json.RawMessage) ([]domain.Signal, error) {
	p, err := fields(body)
	if err != nil {
		return nil, err
	}
	field := func(names ...string) string {
		for _, k := range names {
			if v := scalar(p[k]); v != "" {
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
		return nil, domain.Invalid("alarm", "expected host, chart and alarm name or an alert ID")
	}
	sig := domain.Signal{ExternalKey: key, Name: cmp.Or(alarm, key), Summary: field("info", "message", "summary"), URL: field("goto_url", "alert_url", "url"),
		Labels: map[string]string{"host": host, "chart": chart, "alarm": alarm}}
	switch strings.ToUpper(field("status", "severity")) {
	case "CRITICAL":
		sig.State = domain.CheckFiring
	case "WARNING":
		sig.State, sig.Impact = domain.CheckFiring, domain.ImpactDegraded
	case "CLEAR":
		sig.State = domain.CheckOK
	case "REMOVED", "UNDEFINED", "UNINITIALIZED":
		sig.State = domain.CheckUnknown
	default:
		return nil, domain.Invalid("status", "expected a Netdata alarm status")
	}
	sig.OccurredAt, err = eventTime(field("when", "date", "timestamp", "time"))
	if err != nil {
		return nil, err
	}
	return []domain.Signal{sig}, nil
}
