package monitor

import (
	"cmp"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func setDefaults(m *domain.Monitor) {
	m.TimeoutSeconds = cmp.Or(m.TimeoutSeconds, 10)
	m.FailuresToFire = cmp.Or(m.FailuresToFire, m.Kind.DefaultFailures())
	c := &m.Config
	switch m.Kind {
	case domain.MonitorHTTP:
		c.Method = cmp.Or(strings.ToUpper(c.Method), "GET")
	case domain.MonitorDNS:
		c.RecordType = cmp.Or(strings.ToUpper(c.RecordType), "A")
		portless := !strings.Contains(c.Resolver, ":") || net.ParseIP(c.Resolver) != nil
		if c.Resolver != "" && portless {
			c.Resolver = net.JoinHostPort(c.Resolver, "53")
		}
	}
}

func validate(m *domain.Monitor) error {
	setDefaults(m)
	if strings.TrimSpace(m.Name) == "" {
		return domain.Invalid("name", "is required")
	}
	if m.IntervalSeconds < 10 || m.IntervalSeconds > 2678400 {
		return domain.Invalid("intervalSeconds", "must be between 10 and 2678400")
	}
	if m.TimeoutSeconds < 1 || m.TimeoutSeconds > 60 {
		return domain.Invalid("timeoutSeconds", "must be between 1 and 60")
	}
	if m.FailuresToFire < 1 || m.FailuresToFire > 20 {
		return domain.Invalid("failuresToFire", "must be between 1 and 20")
	}
	c := &m.Config
	switch m.Kind {
	case domain.MonitorHeartbeat:
		if c.HeartbeatGrace < 0 || c.HeartbeatGrace > math.MaxInt64/int64(time.Second)-m.IntervalSeconds {
			return domain.Invalid("config.heartbeatGraceSeconds", "must be a non-negative duration")
		}
	case domain.MonitorHTTP:
		return validateHTTP(c)
	case domain.MonitorTCP:
		if !validAddress(c.Address) {
			return domain.Invalid("config.address", "expected a host and port")
		}
	case domain.MonitorDNS:
		if strings.TrimSpace(c.Hostname) == "" {
			return domain.Invalid("config.hostname", "is required")
		}
		switch c.RecordType {
		case "A", "AAAA", "CNAME", "MX", "TXT":
		default:
			return domain.Invalid("config.recordType", "expected A, AAAA, CNAME, MX or TXT")
		}
		if c.Resolver != "" && !validAddress(c.Resolver) {
			return domain.Invalid("config.resolver", "expected a host with an optional port")
		}
	default:
		return domain.Invalid("kind", "expected heartbeat, http, tcp or dns")
	}
	return nil
}

func validAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n <= 65535
}

func validateHTTP(c *domain.MonitorConfig) error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return domain.Invalid("config.url", "expected an HTTP or HTTPS URL without credentials")
	}
	if c.CertDaysLeft < 0 || int64(c.CertDaysLeft) > math.MaxInt64/int64(24*time.Hour) || c.CertDaysLeft > 0 && u.Scheme != "https" {
		return domain.Invalid("config.certDaysLeft", "use a positive number of days with HTTPS")
	}
	if strings.ContainsAny(c.Method, " \r\n\t") {
		return domain.Invalid("config.method", "expected an HTTP method")
	}
	for k, v := range c.Headers {
		if k == "" || strings.ContainsAny(k+v, "\r\n") {
			return domain.Invalid("config.headers", "expected single-line HTTP headers")
		}
		for _, ref := range secretRef.FindAllStringSubmatch(v, -1) {
			if slices.Contains(core.GeneratedSecrets, ref[1]) {
				return domain.Invalid("config.headers", "%s belongs to Firstline and can't be sent anywhere", ref[1])
			}
		}
	}
	for _, status := range c.ExpectStatus {
		if _, _, ok := statusRange(status); !ok {
			return domain.Invalid("config.expectStatus", "expected a status code or range such as 200-299")
		}
	}
	return nil
}

func statusRange(status string) (int, int, bool) {
	low, high, both := strings.Cut(status, "-")
	if !both {
		high = low
	}
	a, err1 := strconv.Atoi(low)
	b, err2 := strconv.Atoi(high)
	return a, b, err1 == nil && err2 == nil && a >= 100 && a <= b && b <= 599
}
