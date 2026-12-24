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
	"github.com/zackpollard/firstline/internal/probe"
)

func setDefaults(m *domain.Monitor) {
	m.TimeoutSeconds = cmp.Or(m.TimeoutSeconds, 10)
	m.FailuresToFire = cmp.Or(m.FailuresToFire, m.Kind.DefaultFailures())
	c := &m.Config
	switch m.Kind {
	case domain.MonitorHeartbeat:
		if c.Schedule != "" && c.HeartbeatGrace == 0 {
			c.HeartbeatGrace = 60 * 60
		}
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
	if scheduled := m.Kind == domain.MonitorHeartbeat && m.Config.Schedule != ""; scheduled && m.IntervalSeconds != 0 {
		return domain.Invalid("intervalSeconds", "leave it out when there's a schedule")
	} else if !scheduled && (m.IntervalSeconds < 10 || m.IntervalSeconds > 2678400) {
		return domain.Invalid("intervalSeconds", "must be between 10 and 2678400")
	}
	if m.TimeoutSeconds < 1 || m.TimeoutSeconds > 60 {
		return domain.Invalid("timeoutSeconds", "must be between 1 and 60")
	}
	if m.FailuresToFire < 1 || m.FailuresToFire > 20 {
		return domain.Invalid("failuresToFire", "must be between 1 and 20")
	}
	if m.Slug != "" && m.Kind != domain.MonitorHeartbeat {
		return domain.Invalid("slug", "only heartbeats have one")
	}
	if m.Slug != "" && !slugPattern.MatchString(m.Slug) {
		return domain.Invalid("slug", "use up to 100 small letters, numbers, dashes and underscores")
	}
	c := &m.Config
	if m.RunnerID != nil {
		if err := validateFromRunner(m.Kind, c); err != nil {
			return err
		}
	}
	switch m.Kind {
	case domain.MonitorHeartbeat:
		if err := validateSchedule(c); err != nil {
			return err
		}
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
	case domain.MonitorPing:
		if c.Hostname == "" || strings.ContainsAny(c.Hostname, " /\r\n\t") || strings.Contains(c.Hostname, ":") && net.ParseIP(c.Hostname) == nil {
			return domain.Invalid("config.hostname", "expected a name or an address without a port")
		}
	default:
		return domain.Invalid("kind", "expected heartbeat, http, tcp, dns or ping")
	}
	return nil
}

// validateFromRunner refuses what a runner refuses too.
func validateFromRunner(kind domain.MonitorKind, c *domain.MonitorConfig) error {
	switch {
	case kind == domain.MonitorHeartbeat:
		return domain.Invalid("runnerId", "a heartbeat isn't checked from anywhere, because its job reports here")
	case len(c.Headers) > 0:
		return domain.Invalid("config.headers", "a check from a runner can't send headers yet")
	case kind == domain.MonitorHTTP && c.Method != "GET" && c.Method != "HEAD":
		return domain.Invalid("config.method", "a check from a runner can only use GET or HEAD")
	case kind == domain.MonitorDNS && c.Resolver == "":
		return domain.Invalid("config.resolver", "a check from a runner has to name its resolver")
	}
	return nil
}

func validateSchedule(c *domain.MonitorConfig) error {
	if c.Schedule == "" {
		if c.Timezone != "" {
			return domain.Invalid("config.timezone", "only a schedule has a time zone")
		}
		return nil
	}
	if _, err := domain.ParseSchedule(c.Schedule); err != nil {
		return domain.Invalid("config.schedule", "%s", err)
	}
	// Local would be another zone on every machine.
	if _, err := time.LoadLocation(c.Timezone); err != nil || c.Timezone == "Local" {
		return domain.Invalid("config.timezone", "expected a time zone such as Europe/London")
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
	if days := c.CertWarnDays; days != nil {
		switch {
		case *days < 0 || *days > 365:
			return domain.Invalid("config.certWarnDays", "must be between 0 and 365")
		case *days > 0 && (u.Scheme != "https" || c.SkipTLSVerify):
			return domain.Invalid("config.certWarnDays", "needs HTTPS with a certificate that's checked")
		case c.CertDaysLeft > 0:
			return domain.Invalid("config.certWarnDays", "use this or certDaysLeft, not both")
		}
	}
	if strings.ContainsAny(c.Method, " \r\n\t") {
		return domain.Invalid("config.method", "expected an HTTP method")
	}
	for k, v := range c.Headers {
		if k == "" || strings.ContainsAny(k+v, "\r\n") {
			return domain.Invalid("config.headers", "expected single-line HTTP headers")
		}
		for _, ref := range domain.SecretRef.FindAllStringSubmatch(v, -1) {
			if slices.Contains(core.GeneratedSecrets, ref[1]) {
				return domain.Invalid("config.headers", "%s belongs to Firstline and can't be sent anywhere", ref[1])
			}
		}
	}
	for _, status := range c.ExpectStatus {
		if _, _, ok := probe.StatusRange(status); !ok {
			return domain.Invalid("config.expectStatus", "expected a status code or range such as 200-299")
		}
	}
	return nil
}
