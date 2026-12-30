package content

import (
	"cmp"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// ToMonitor starts off. A monitor doesn't ask before it sends the request.
func ToMonitor(m file.Monitor) domain.Monitor {
	return domain.Monitor{Name: m.Name, Kind: m.Kind, IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds,
		Config: domain.MonitorConfig{Request: m.Request, ExpectStatus: m.ExpectStatus, Read: &m.Read, Help: m.Help}}
}

// fromMonitor leaves out what the installer decides, and everything a run changes.
func fromMonitor(m domain.Monitor) file.Monitor {
	v := file.Monitor{Name: m.Name, Kind: m.Kind, Request: m.Config.Request, IntervalSeconds: m.IntervalSeconds,
		TimeoutSeconds: m.TimeoutSeconds, ExpectStatus: m.Config.ExpectStatus, Help: m.Config.Help}
	if m.Config.Read != nil {
		v.Read = *m.Config.Read
	}
	return v
}

func previewMonitor(m file.Monitor) string {
	lines := []string{"Sends " + m.Request + " every " + duration(int(m.IntervalSeconds)) + " without asking, once you turn it on.",
		"Waits up to " + duration(cmp.Or(int(m.TimeoutSeconds), 10)) + " for status " + cmp.Or(strings.Join(m.ExpectStatus, ", "), "200-299") + "."}
	var conditions []string
	for _, name := range sorted(m.Read.Only) {
		values := m.Read.Only[name]
		if len(values) == 1 {
			conditions = append(conditions, domain.Quote(name)+" is "+domain.Quote(values[0]))
		} else {
			conditions = append(conditions, domain.Quote(name)+" is one of "+fields(values))
		}
	}
	list := "the answer"
	if m.Read.List != "" {
		list = domain.Quote(m.Read.List)
	}
	entries := "Counts each entry in " + list
	if len(conditions) > 0 {
		entries += " where " + and(conditions)
	}
	lines = append(lines, entries+".", "Shows "+fields(m.Read.Text)+".")
	if len(m.Read.ID) > 0 {
		lines = append(lines, "Recognises the same problem by "+fields(m.Read.ID)+".")
	}
	if m.Read.Link != "" {
		lines = append(lines, "Links to "+domain.Quote(m.Read.Link)+".")
	}
	if m.Help != "" {
		lines = append(lines, "", m.Help)
	}
	return strings.Join(lines, "\n")
}
