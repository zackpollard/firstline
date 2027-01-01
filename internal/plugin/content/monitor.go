package content

import (
	"cmp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/appreport"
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
	list := "the answer"
	if m.Read.List != "" {
		list = domain.Quote(m.Read.List)
	}
	entries := "Counts each entry in " + list
	if len(m.Read.Only) > 0 {
		entries += " where " + and(conditions(m.Read.Only))
	}
	lines = append(lines, entries+".")
	for _, condition := range conditions(m.Read.Except) {
		lines = append(lines, "Passes over an entry if "+condition+".")
	}
	lines = append(lines, "Shows "+reads(m.Read.Text)+".")
	if len(m.Read.ID) > 0 {
		lines = append(lines, "Recognises the same problem by "+reads(m.Read.ID)+".")
	}
	if m.Read.Link != "" {
		lines = append(lines, "Links to "+read(m.Read.Link)+".")
	}
	if m.Help != "" {
		lines = append(lines, "", m.Help)
	}
	return strings.Join(lines, "\n")
}

// conditions says in words what each field has to have.
func conditions(rules map[string][]string) []string {
	var said []string
	for _, name := range sorted(rules) {
		values := rules[name]
		if slices.Contains(values, appreport.Any) {
			said = append(said, read(name)+" is there")
		} else if len(values) == 1 {
			said = append(said, read(name)+" is "+domain.Quote(values[0]))
		} else {
			said = append(said, read(name)+" is one of "+fields(values))
		}
	}
	return said
}

// read says what a rule for reading goes by, in words where it isn't a field.
func read(path string) string {
	if path == appreport.NameOf {
		return "its name in the list"
	}
	return domain.Quote(path)
}

func reads(paths []string) string {
	said := make([]string, len(paths))
	for i, path := range paths {
		said[i] = read(path)
	}
	return and(said)
}
