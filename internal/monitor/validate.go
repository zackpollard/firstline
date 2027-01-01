package monitor

import (
	"cmp"
	"errors"
	"math"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/appreport"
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
	case domain.MonitorApp:
		c.Help = strings.TrimSpace(c.Help)
	}
}

// validate checks a monitor's settings as saving does, name included.
func validate(m *domain.Monitor) error { return validateNamed(m, true) }

// validateNamed checks a monitor's settings. needName is false for a try before saving:
// somebody tries before they think of a name.
func validateNamed(m *domain.Monitor, needName bool) error {
	setDefaults(m)
	if needName && strings.TrimSpace(m.Name) == "" {
		return domain.Invalid("name", "is required")
	}
	low := int64(10)
	if m.Kind == domain.MonitorApp {
		low = 300
	}
	if scheduled := m.Kind == domain.MonitorHeartbeat && m.Config.Schedule != ""; scheduled && m.IntervalSeconds != 0 {
		return domain.Invalid("intervalSeconds", "leave it out when there's a schedule")
	} else if !scheduled && (m.IntervalSeconds < low || m.IntervalSeconds > 2678400) {
		return domain.Invalid("intervalSeconds", "must be between %d and 2678400", low)
	}
	maxTimeout := int64(60)
	if m.Kind == domain.MonitorApp {
		// An app that tests ten sign-ins one after another needs longer than a probe does.
		maxTimeout = 300
	}
	if m.TimeoutSeconds < 1 || m.TimeoutSeconds > maxTimeout {
		return domain.Invalid("timeoutSeconds", "must be between 1 and %d", maxTimeout)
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
	if m.Kind != domain.MonitorApp {
		// A named request and what to read out of its answer are an app report's own settings.
		switch {
		case c.Request != "":
			return domain.Invalid("config.request", "only an app report has one")
		case c.Read != nil:
			return domain.Invalid("config.read", "only an app report has one")
		case c.Help != "":
			return domain.Invalid("config.help", "only an app report has one")
		}
	}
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
	case domain.MonitorApp:
		return validateApp(c)
	default:
		return domain.Invalid("kind", "expected heartbeat, http, tcp, dns, ping or app")
	}
	return nil
}

// validateFromRunner refuses what a runner refuses too.
func validateFromRunner(kind domain.MonitorKind, c *domain.MonitorConfig) error {
	switch {
	case kind == domain.MonitorHeartbeat:
		return domain.Invalid("runnerId", "a heartbeat isn't checked from anywhere, because its job reports here")
	case kind == domain.MonitorApp:
		return domain.Invalid("runnerId", "the named request says where it runs")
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

var requestName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// validateApp checks the settings only an app report has. Whether the named request exists is
// left to the requests themselves, so a monitor can be written before its request is.
func validateApp(c *domain.MonitorConfig) error {
	if c.Request == "" {
		return domain.Invalid("config.request", "is required")
	}
	if len(c.Request) > 100 || !requestName.MatchString(c.Request) {
		return domain.Invalid("config.request", "use up to 100 small letters, numbers and single dashes between them")
	}
	if c.Read == nil {
		return domain.Invalid("config.read.text", "is required")
	}
	if err := appreport.Rules(*c.Read).Validate(); err != nil {
		var field *appreport.FieldError
		if errors.As(err, &field) {
			return domain.Invalid("config.read."+field.Field, "%s", err)
		}
		return domain.Invalid("config.read", "%s", err)
	}
	read := c.Read
	switch {
	case len(read.Only) > 20:
		return domain.Invalid("config.read.only", "at most 20 fields in only")
	case len(read.Except) > 20:
		return domain.Invalid("config.read.except", "at most 20 fields in except")
	case len(read.ID) > 20:
		return domain.Invalid("config.read.id", "at most 20 fields in id")
	case len(read.Text) > 20:
		return domain.Invalid("config.read.text", "at most 20 fields in text")
	}
	// Paths and values stay short enough to compare and join without bound.
	tooLong := func(s string) bool { return utf8.RuneCountInString(s) > 200 }
	type namedPath struct{ field, path string }
	paths := []namedPath{{"config.read.list", read.List}, {"config.read.link", read.Link}}
	for _, p := range read.ID {
		paths = append(paths, namedPath{"config.read.id", p})
	}
	for _, p := range read.Text {
		paths = append(paths, namedPath{"config.read.text", p})
	}
	for field, rules := range map[string]map[string][]string{"only": read.Only, "except": read.Except} {
		for name, values := range rules {
			if len(values) > 50 {
				return domain.Invalid("config.read."+field, "at most 50 values for one %s field", field)
			}
			paths = append(paths, namedPath{"config.read." + field, name})
			for _, v := range values {
				if tooLong(v) {
					return domain.Invalid("config.read."+field, "a value is at most 200 characters")
				}
			}
		}
	}
	for _, p := range paths {
		if tooLong(p.path) {
			return domain.Invalid(p.field, "a path is at most 200 characters")
		}
	}
	if utf8.RuneCountInString(c.Help) > 2000 {
		return domain.Invalid("config.help", "at most 2000 characters")
	}
	// Some apps answer 400 together with the list when something is wrong.
	for _, status := range c.ExpectStatus {
		if _, _, ok := probe.StatusRange(status); !ok {
			return domain.Invalid("config.expectStatus", "expected a status code or range such as 200-299")
		}
	}
	return nil
}
