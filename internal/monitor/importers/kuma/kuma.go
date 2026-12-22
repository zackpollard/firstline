// Package kuma reads the monitors in the database file of Uptime Kuma.
package kuma

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/monitor/importers"
)

const (
	// textLimit is more than any setting needs that Firstline has too.
	textLimit = 4000
	// The most that Firstline's monitors take.
	mostFailures = 20
	mostTimeout  = 60
)

// smallCopy also has the changes that are still in the second file. The heartbeats, which can take
// up gigabytes, stay behind. It uses what Uptime Kuma has itself, because some of its images have
// no sqlite3 command.
const smallCopy = `node -e "new (require('@louislam/sqlite3').Database)('data/kuma.db').exec(\"ATTACH 'data/monitors.db' AS f; CREATE TABLE f.monitor AS SELECT * FROM monitor; CREATE TABLE f.tag AS SELECT * FROM tag; CREATE TABLE f.monitor_tag AS SELECT * FROM monitor_tag;\", e => console.log(e || 'Done.'))"`

func read(ctx context.Context, r importers.Request) ([]importers.Proposal, error) {
	rows, err := open(ctx, r.File)
	if err != nil {
		return nil, err
	}
	byID := map[string]row{}
	for _, m := range rows {
		byID[m.text("id")] = m
	}
	list := make([]importers.Proposal, len(rows))
	for i, m := range rows {
		list[i] = m.proposal(paused(m, byID))
	}
	return list, nil
}

// paused reports whether a monitor is, or a group that it's in.
func paused(m row, byID map[string]row) bool {
	for range len(byID) { // so that a group inside itself comes to an end
		if !m.flag("active") {
			return true
		}
		parent, ok := byID[m.text("parent")]
		if !ok {
			return false
		}
		m = parent
	}
	return false
}

// row is a monitor's settings by the name of the column. Which ones there are depends on the
// version, and in a file from anywhere each can hold anything.
type row struct {
	cells map[string]string
	tags  []string
}

func (m row) text(name string) string { return strings.TrimSpace(m.cells[name]) }

func (m row) flag(name string) bool { return m.number(name) != 0 }

func (m row) number(name string) int64 {
	n, err := strconv.ParseFloat(m.text(name), 64)
	if err != nil || n < -1e9 || n > 1e9 {
		return 0
	}
	return int64(n)
}

func (m row) proposal(paused bool) importers.Proposal {
	p := importers.Proposal{
		Key: m.text("id"), Labels: importers.Labels(m.tags),
		Monitor: importers.Monitor{
			Name: m.cells["name"], Enabled: !paused,
			IntervalSeconds: m.number("interval"),
		},
	}
	if m.text("name") == "" {
		p.Monitor.Name = "Monitor " + m.text("id")
	}
	for _, value := range m.cells {
		if len(value) > textLimit {
			p.Refused = "One of its settings is too long for Firstline."
			return p
		}
	}
	if m.flag("upside_down") {
		p.Refused = "It's upside down: it's fine when the address doesn't answer. Firstline has nothing like that."
		return p
	}
	change := func(when bool, format string, args ...any) {
		if when {
			p.Changed = append(p.Changed, fmt.Sprintf(format, args...))
		}
	}
	change(paused, "It's paused there, so it comes in switched off.")
	if p.Monitor.IntervalSeconds < 10 {
		p.Monitor.IntervalSeconds = 10
		change(true, "It's checked every 10 seconds, which is as often as Firstline does it.")
	}
	switch kind := m.text("type"); kind {
	case "http", "keyword":
		m.http(&p, change)
	case "port":
		p.Monitor.Kind = importers.TCP
		p.Monitor.Config.Address = net.JoinHostPort(m.text("hostname"), m.text("port"))
	case "ping":
		p.Monitor.Kind, p.Monitor.Config.Hostname = importers.Ping, m.text("hostname")
	case "dns":
		m.dns(&p, change)
	case "push":
		p.Monitor.Kind, p.Monitor.FailuresToFire = importers.Heartbeat, 1
		p.Monitor.Config.HeartbeatGrace = m.patience()
		change(true, "Its job has to report to a new address, which you see once it's in.")
		return p
	case "group":
		p.Refused = "It's a group, and Firstline has none. The monitors in it come in by themselves."
	case "json-query":
		p.Refused = "It looks for a value in JSON, which Firstline can't. Add it by hand as a web address, with a text that has to be in the answer."
	default:
		p.Refused = fmt.Sprintf("Firstline has nothing that checks this. Its type is %.30q in Uptime Kuma.", kind)
	}
	m.failures(&p.Monitor, change)
	m.timeout(&p, change)
	return p
}

type change = func(when bool, format string, args ...any)

// patience is how many seconds after its first failure a monitor counts as down there.
func (m row) patience() int64 {
	return max(m.number("maxretries"), 0) * cmp.Or(max(m.number("retry_interval"), 0), max(m.number("interval"), 0))
}

// failures has it fire after about the same time. There's no interval for retries here.
func (m row) failures(to *importers.Monitor, change change) {
	theirs, ours := m.patience(), func() int64 { return int64(to.FiresAfter() / time.Second) }
	if to.FailuresToFire = 1; theirs == 0 {
		return
	}
	to.FailuresToFire = 2
	more := (theirs - ours() + to.IntervalSeconds/2) / to.IntervalSeconds
	to.FailuresToFire += int(min(max(more, 0), mostFailures-2))
	apart := theirs - ours()
	change(max(apart, -apart) >= 60, "It counts as down about %s after the first failure instead of %s.", spoken(ours()), spoken(theirs))
}

func spoken(seconds int64) string {
	if seconds < 120 {
		return fmt.Sprintf("%d seconds", seconds)
	}
	return fmt.Sprintf("%d minutes", (seconds+30)/60)
}

func (m row) timeout(p *importers.Proposal, change change) {
	seconds := m.number("timeout")
	if seconds <= 0 { // what Kuma does before the column has a value
		seconds = p.Monitor.IntervalSeconds * 8 / 10
	}
	p.Monitor.TimeoutSeconds = min(max(seconds, 1), mostTimeout)
	change(seconds > mostTimeout, "It waits %d seconds for an answer instead of %d.", mostTimeout, seconds)
}

func (m row) http(p *importers.Proposal, change change) {
	p.Monitor.Kind = importers.HTTP
	c := &p.Monitor.Config
	c.URL, c.Method = m.text("url"), cmp.Or(strings.ToUpper(m.text("method")), "GET")
	c.SkipTLSVerify = m.flag("ignore_tls")
	c.NoRedirects = m.text("maxredirects") != "" && m.number("maxredirects") == 0
	if m.text("type") == "keyword" {
		c.ExpectBody = m.text("keyword")
		if m.flag("invert_keyword") {
			p.Refused = "It's down when the answer has a text in it, and Firstline only looks for one that has to be there."
		}
	}
	if m.flag("has_body") {
		p.Refused = "It sends something along with the request, which Firstline can't."
	}
	var accepted []string
	if codes := m.text("accepted_statuscodes_json"); codes != "" {
		if err := json.Unmarshal([]byte(codes), &accepted); err != nil {
			p.Refused = "The status codes that it accepts can't be read."
		}
	}
	if !slices.Equal(accepted, []string{"200-299"}) { // Firstline's usual ones too
		c.ExpectStatus = accepted
	}
	login := false
	if u, err := url.Parse(c.URL); err == nil {
		if u.User != nil {
			login, u.User = true, nil
			c.URL = u.String()
		}
		if u.Scheme == "https" && !c.SkipTLSVerify && !m.flag("expiry_notification") {
			c.CertWarnDays = new(int)
		}
	}
	login = login || m.flag("has_login")
	change(login, "It signs in there, and the login stays behind. Until you add it as a header with a stored secret, this checks the address without one.")
	m.headers(c, login, change)
	change(m.text("proxy_id") != "", "It goes through a proxy there. Here, it doesn't.")
	change(m.flag("cache_bust"), "It makes each address different there to get past caches. Here, it doesn't.")
	if family := m.text("ip_family"); family == "ipv4" || family == "ipv6" {
		change(true, "It only uses %s there. Here, it uses what the name has.", strings.Replace(family, "ip", "IP", 1))
	}
}

// harmless headers hold no credential. What another one holds, nobody can tell.
var harmless = []string{"Accept", "Accept-Language", "Cache-Control", "Content-Type", "User-Agent"}

func (m row) headers(c *importers.Config, login bool, change change) {
	text := m.text("headers")
	if text == "" {
		return
	}
	var all map[string]any
	if err := json.Unmarshal([]byte(text), &all); err != nil {
		change(true, "Its headers can't be read, so they stay behind.")
		return
	}
	var left []string
	for _, name := range slices.Sorted(maps.Keys(all)) {
		value, ok := all[name].(string)
		known := slices.ContainsFunc(harmless, func(h string) bool { return strings.EqualFold(h, name) })
		switch {
		case ok && known:
			if c.Headers == nil {
				c.Headers = map[string]string{}
			}
			c.Headers[name] = value
		case !login || !strings.EqualFold(name, "Authorization"):
			left = append(left, name)
		}
	}
	change(len(left) > 0, "Some headers stay behind, because they can hold a password or a key: %s. Add them by hand, with a stored secret.", strings.Join(left, ", "))
}

func (m row) dns(p *importers.Proposal, change change) {
	p.Monitor.Kind = importers.DNS
	c := &p.Monitor.Config
	c.Hostname, c.RecordType = m.text("hostname"), cmp.Or(m.text("dns_resolve_type"), "A")
	if !slices.Contains([]string{"A", "AAAA", "CNAME", "MX", "TXT"}, c.RecordType) {
		p.Refused = fmt.Sprintf("Firstline doesn't look up %s records.", c.RecordType)
	}
	first, more, _ := strings.Cut(m.text("dns_resolve_server"), ",")
	if first = strings.Trim(strings.TrimSpace(first), "[]"); first != "" {
		c.Resolver = net.JoinHostPort(first, strconv.FormatInt(cmp.Or(m.number("port"), 53), 10))
	}
	change(strings.TrimSpace(more) != "", "It asks only the first of its name servers.")
	if conditions := m.text("conditions"); conditions != "" && conditions != "[]" && conditions != "null" {
		change(true, "It has conditions for the answer there. Here, any answer will do until you say which record there has to be.")
	}
}

func Definition() importers.Definition {
	return importers.Definition{
		Info: integration.Info{
			Kind: "kuma", Name: "Uptime Kuma", Description: "Reads the monitors in its database file. Logins and keys in it stay there.", Docs: "docs/monitoring.md#moving-from-another-tool",
			Capabilities: []integration.Capability{{Name: importers.File}},
			Display: integration.Display{Guide: &integration.Guide{
				Steps: []integration.Step{
					{
						Say:  "Run this command in the folder where Uptime Kuma is installed, which is `/app` in its container. It makes `monitors.db` in the `data` folder there, a small copy with only the monitors and their tags. Uptime Kuma can go on running.",
						Code: &integration.Code{Label: "Command", Text: smallCopy},
					},
					{Say: "Bring `monitors.db` to this device, for example with `docker cp uptime-kuma:/app/data/monitors.db .`, and choose it here. The logins of your monitors are still in it, so delete both copies afterwards."},
					{Say: "If you can't run the command, stop Uptime Kuma and choose its `kuma.db`, which can be up to 4 GB. While Uptime Kuma runs, its newest changes are in a second file, `kuma.db-wal`. A copy of `kuma.db` alone can then lack them, and nothing would tell you."},
				},
				Test: integration.Step{Say: "You see what would come in before anything is added. Firstline removes the file as soon as it's read."},
				Notes: []integration.Step{
					{Say: "If something between you and Firstline refuses a large file, such as a reverse proxy, that has a limit of its own for uploads."},
					{Say: "Uptime Kuma 2 can also keep its data in MariaDB. There's no such file then, so its monitors can't come in this way."},
				},
			}},
		},
		Read: read,
	}
}
