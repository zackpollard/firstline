package domain

import (
	"regexp"
	"strings"
	"time"
)

func (m Monitor) grace() time.Duration {
	return time.Duration(m.Config.HeartbeatGrace) * time.Second
}

// Zone is where a heartbeat's times are read.
func (m Monitor) Zone() *time.Location {
	zone, err := time.LoadLocation(m.Config.Timezone)
	if err != nil {
		return time.UTC
	}
	return zone
}

// DueAfter is when the next report has to be in after one at t.
func (m Monitor) DueAfter(t time.Time) time.Time {
	if m.Config.Schedule == "" {
		return t.Add(time.Duration(m.IntervalSeconds)*time.Second + m.grace())
	}
	schedule, err := ParseSchedule(m.Config.Schedule)
	if err != nil { // nothing saves one like that
		return t.Add(24*time.Hour + m.grace())
	}
	// Clocks disagree: a job that reports at 02:59:59 for 03:00 has run.
	return schedule.Next(t.Add(time.Minute).In(m.Zone())).UTC().Add(m.grace())
}

// DueAfterMiss is the deadline that follows one that passed. It counts from when the report was
// expected, so that no run is left out when the grace is longer than the time between two.
func (m Monitor) DueAfterMiss(now time.Time) time.Time { return m.DueAfter(now.Add(-m.grace())) }

// DueAfterEdit is the deadline of a heartbeat that has just changed from old. It still counts
// from the last report, because an edit isn't a reason to expect another. A deadline that has
// passed only by the new settings was never one.
func (m Monitor) DueAfterEdit(old Monitor, now time.Time) time.Time {
	if old.LastRunAt == nil || !old.Enabled || !m.Enabled {
		return m.DueAfter(now)
	}
	due, instead := m.DueAfter(*old.LastRunAt), m.DueAfter(now)
	if m.IntervalSeconds == old.IntervalSeconds && m.Config.Schedule == old.Config.Schedule && m.Config.Timezone == old.Config.Timezone {
		// It waits for the same run as before, so the edit mustn't hide that one.
		due, instead = old.NextRunAt.Add(m.grace()-old.grace()), old.NextRunAt
	}
	if !due.After(now) && old.NextRunAt.After(now) {
		return instead
	}
	return due
}

// ExpectedFrom is the earliest that the report which the deadline waits for could have come.
func (m Monitor) ExpectedFrom() time.Time {
	from := m.NextRunAt.Add(-2 * m.grace())
	if m.Config.Schedule != "" {
		from = m.NextRunAt.Add(-m.grace() - time.Minute)
	}
	if m.LastRunAt != nil && m.LastRunAt.After(from) {
		return *m.LastRunAt
	}
	return from
}

// WaitsFor reports whether the deadline waits for the run that started then. Without a grace, a run
// that ends as the next report is due may have begun right after the last one.
func (m Monitor) WaitsFor(started time.Time) bool {
	from := m.ExpectedFrom()
	if m.Config.HeartbeatGrace == 0 {
		from = from.Add(-m.RunLimit())
	}
	return !started.Before(from)
}

// RunLimit is how long a run may take.
func (m Monitor) RunLimit() time.Duration {
	if m.Config.HeartbeatGrace > 0 {
		return m.grace()
	}
	return time.Duration(m.IntervalSeconds) * time.Second
}

// CountsUnfinished reports whether a run that doesn't end in time is a failure.
func (m Monitor) CountsUnfinished() bool {
	return m.Config.IgnoreUnfinished == nil || !*m.Config.IgnoreUnfinished
}

// RetryAfter is how soon a probe looks again after a failure.
func (m Monitor) RetryAfter() time.Duration {
	every := time.Duration(m.IntervalSeconds) * time.Second
	if m.Kind == MonitorApp {
		// An app report keeps its whole interval: its request is only due then, so looking
		// again early would only repeat the call.
		return every
	}
	return min(every, max(every/3, 10*time.Second), time.Minute)
}

// FiresAfter is how long after the first failure a probe that needs more than one fires. Only the
// second look is an early one: whoever asks for more failures wants to ride out something longer.
func (m Monitor) FiresAfter() time.Duration {
	if m.FailuresToFire < 2 {
		return 0
	}
	return m.RetryAfter() + time.Duration(int64(m.FailuresToFire-2)*m.IntervalSeconds)*time.Second
}

// UncheckedFor is how long nobody has been able to look at it and nothing else said so. While its
// runner is away, the check for the connection does, but that takes a minute each time.
func (m Monitor) UncheckedFor(now time.Time) time.Duration {
	return now.Sub(*m.UncheckedSince) - time.Duration(m.AwayMS)*time.Millisecond
}

// CertificateKey is the external key of the check for the monitor's certificate.
func (m Monitor) CertificateKey() string { return m.ID + CertificateSuffix }

const CertificateSuffix = ":certificate"

func (m Monitor) CertificateName() string { return "Certificate of " + m.Name }

func (m Monitor) CertificateLabels() map[string]string { return map[string]string{"monitor": m.Name} }

// ProblemSuffix marks the external key of a problem's check: the monitor's ID, this, then the problem's key.
const ProblemSuffix = ":problem:"

// ProblemKey is the external key of the check of one problem an app reported.
func (m Monitor) ProblemKey(key string) string { return m.ID + ProblemSuffix + key }

// problemKeyPattern is a problem's own key: 16 hex characters, as appreport writes them.
var problemKeyPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ProblemMonitorID is the ID of the monitor a problem's check belongs to, read from the check's
// external key. The second result is false for a key that only looks like a problem's: a
// problem's own key is 16 hex characters, or MoreKey for the check that says how much an answer
// left out. Whether a monitor with that ID exists is the store's to say.
func ProblemMonitorID(key string) (string, bool) {
	id, rest, ok := strings.Cut(key, ProblemSuffix)
	if !ok || id == "" {
		return "", false
	}
	if rest != MoreKey && !problemKeyPattern.MatchString(rest) {
		return "", false
	}
	return id, true
}

// MoreKey is the key of the check that says how much an answer left out. A problem's own key is
// 16 hex characters, so no problem is ever called this.
const MoreKey = "more"

// NameSeparator joins a monitor's name and a problem's text in a check's name, and a report's
// name and its note in "What to do about <name>". It is an en dash with spaces, not ": ": the
// masking of secrets reads "name: value" as a setting and hides the value, and a report called
// "Library tokens" would hide the first word of its problem.
const NameSeparator = " – "

// MoreProblemsName is the name of the check that says how much an answer left out.
func (m Monitor) MoreProblemsName() string { return m.Name + NameSeparator + "more problems" }

// problemNameLimit is how many characters a problem's check name may have, the ellipsis included.
const problemNameLimit = 120

// ProblemName is the name of a problem's check: the monitor's name and the text, cut short with an ellipsis.
func (m Monitor) ProblemName(text string) string {
	name := m.Name + NameSeparator + text
	r := []rune(name)
	if len(r) <= problemNameLimit {
		return name
	}
	return string(r[:problemNameLimit-1]) + "…"
}

func (m Monitor) ProblemLabels() map[string]string { return map[string]string{"monitor": m.Name} }

// AppProblem is what an app reported about itself, as the store keeps it. CheckID is nil until
// the problem counts, and OverSince is set once a readable answer without it ended it.
type AppProblem struct {
	Key              string     `json:"key" doc:"The same for the same problem in the next answer"`
	CheckID          *string    `json:"checkId" doc:"The check the problem counts as. Null until it counts"`
	Text             string     `json:"text" doc:"What the app said is wrong"`
	Link             string     `json:"link" doc:"An address to read more, or empty"`
	FirstSeenAt      time.Time  `json:"firstSeenAt"`
	LastSeenAt       time.Time  `json:"lastSeenAt" doc:"When a readable answer last had it"`
	OverSince        *time.Time `json:"overSince" doc:"When a readable answer without it ended it. Null while it's there"`
	Seen             int        `json:"-"` // readable answers in a row that had it
	MutedWithMonitor bool       `json:"-"`
}

// WatchesCertificate reports whether the certificate has a check of its own.
func (m Monitor) WatchesCertificate() bool {
	c := m.Config
	return m.Kind == MonitorHTTP && strings.HasPrefix(strings.ToLower(c.URL), "https:") &&
		!c.SkipTLSVerify && c.CertDaysLeft == 0 && (c.CertWarnDays == nil || *c.CertWarnDays > 0)
}

// Certificate is what a server showed.
type Certificate struct {
	NotBefore time.Time `json:"notBefore"`
	NotAfter  time.Time `json:"notAfter"`
}

const certWarnDays = 14

// Warning is how long before a certificate expires its check fires. Most are renewed when a third of
// their time is left, or a month, and one that's renewed on time shouldn't warn.
func (c MonitorConfig) Warning(cert Certificate) time.Duration {
	if c.CertWarnDays != nil {
		return time.Duration(*c.CertWarnDays) * 24 * time.Hour
	}
	return min(certWarnDays*24*time.Hour, cert.NotAfter.Sub(cert.NotBefore)/4)
}

// ComparedWith is a monitor in the tool that one of ours came from.
type ComparedWith struct {
	// Kind is both that of the importer and that of the source for the tool's alerts.
	Kind string `json:"kind"`
	Key  string `json:"key"` // the external key of its check
	Name string `json:"name"`
}

// ProbeResult is what one look at an address found.
type ProbeResult struct {
	// NotChecked is why nobody looked, so nothing is known about the address.
	NotChecked  string       `json:"notChecked,omitempty"`
	Problem     string       `json:"problem,omitempty"` // empty when all is well
	LatencyMS   int64        `json:"latencyMs"`
	Certificate *Certificate `json:"certificate,omitempty"`
}

// RunnerAway is how long a runner can be out of touch before that means anything. After a restart
// of Firstline they take up to a minute to come back.
const RunnerAway = time.Minute

// RunnerLink is a runner's connection.
type RunnerLink struct {
	ID, Name   string
	Revoked    bool
	LastSeenAt *time.Time
	// The last time that it was away, once that's over.
	GapFrom, GapUntil *time.Time
}

func (r RunnerLink) Away(now time.Time) bool {
	return r.LastSeenAt == nil || now.Sub(*r.LastSeenAt) >= RunnerAway
}

// RunnerCheckSuffix ends the external key of the check for a runner's connection.
const RunnerCheckSuffix = ":connection"

// UncheckedKey is the external key of the check that fires while monitors can't be checked.
const UncheckedKey = "monitors:unchecked"

func (r RunnerLink) CheckKey() string { return r.ID + RunnerCheckSuffix }

type JobState string

const (
	JobRunning    JobState = "running"
	JobOK         JobState = "ok"
	JobFailed     JobState = "failed"
	JobUnfinished JobState = "unfinished"
	JobUnknown    JobState = "unknown"
	JobLogged     JobState = "logged"
)

// MonitorRun is one run of a job, as the job told it. Output is untrusted.
type MonitorRun struct {
	ID        int64      `json:"id"`
	RID       string     `json:"rid,omitempty" doc:"The ID that the job gave this run"`
	State     JobState   `json:"state" enum:"running,ok,failed,unfinished,unknown,logged" doc:"unfinished didn't end in time, unknown wasn't watched to its end, and logged is only a note"`
	StartedAt *time.Time `json:"startedAt" doc:"Null when the job only said how it ended"`
	EndedAt   *time.Time `json:"endedAt"`
	ExitCode  *int       `json:"exitCode"`
	Output    string     `json:"output,omitempty" doc:"The last 10 kB, without credentials"`
}

// MonitorHour is what a monitor's probes found in one hour.
type MonitorHour struct {
	Hour      time.Time `json:"hour"`
	Runs      int64     `json:"runs"`
	Failures  int64     `json:"failures"`
	LowMS     *int64    `json:"lowMs" doc:"Times are of the probes that worked, so they're null when none did"`
	AverageMS *int64    `json:"averageMs"`
	HighMS    *int64    `json:"highMs"`
}

// MonitorUptime is how much of the time a monitor was fine, in percent. Time in which nobody
// knew is left out, and all of it is null when nobody ever did.
type MonitorUptime struct {
	Day   *float64   `json:"day"`
	Month *float64   `json:"month" doc:"The last 30 days"`
	Year  *float64   `json:"year"`
	Since *time.Time `json:"since" doc:"From when on it's known, a year ago at most"`
}

// PingKey opens every heartbeat that has a slug.
type PingKey struct {
	Hint      string     `json:"hint" doc:"Its last characters, or empty when there is none"`
	CreatedAt *time.Time `json:"createdAt"`
	Managed   bool       `json:"managed" doc:"It comes from the config files"`
}

var (
	pingKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,200}$`)
	uuid    = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

// IsUUID accepts the form with dashes, which is the one that jobs use.
func IsUUID(s string) bool { return uuid.MatchString(s) }

// ValidatePingKey refuses a key that's easy to guess, or that would read as a heartbeat's own ID.
func ValidatePingKey(key string) error {
	if !pingKey.MatchString(key) || IsUUID(key) {
		return Invalid("key", "use 16 to 200 letters, numbers, dashes and underscores, but not a UUID")
	}
	return nil
}

// CheckChange is a state that a check took on.
type CheckChange struct {
	State CheckState
	At    time.Time
}

// UptimeFrom works out how long a check was fine from its changes, oldest first.
func UptimeFrom(changes []CheckChange, now time.Time) MonitorUptime {
	var since *time.Time
	share := func(from time.Time) *float64 {
		var fine, known time.Duration
		for i, c := range changes {
			start, end := c.At, now
			if i+1 < len(changes) {
				end = changes[i+1].At
			}
			if start.Before(from) {
				start = from
			}
			if c.State == CheckUnknown || !end.After(start) {
				continue
			}
			if since == nil {
				since = &start
			}
			known += end.Sub(start)
			if c.State == CheckOK {
				fine += end.Sub(start)
			}
		}
		if known == 0 {
			return nil
		}
		return new(100 * float64(fine) / float64(known))
	}
	// The year goes first: it says since when anything is known.
	year := share(now.AddDate(-1, 0, 0))
	return MonitorUptime{Day: share(now.AddDate(0, 0, -1)), Month: share(now.AddDate(0, 0, -30)), Year: year, Since: since}
}
