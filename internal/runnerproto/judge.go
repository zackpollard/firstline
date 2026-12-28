package runnerproto

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

const (
	// AskTool is the entry among a runner's tools that has what its file lists. Its class keeps it
	// out of everything that offers tools, here and in an older core.
	AskTool     = "ask_for_the_rest"
	MaxHostList = 32 << 10
)

// Verdict is what a host's file says about a call.
type Verdict int

const (
	Listed Verdict = iota // or there's nothing in the call that a file could list
	Unlisted
	SwitchedOff // a tool that acts and isn't enabled
	ReadOnly
	NoKernel
)

// Asks reports whether a person can approve it.
func (v Verdict) Asks() bool { return v == Unlisted || v == SwitchedOff }

// Never reports whether the file says no, which nobody can approve.
func (v Verdict) Never() bool { return v == ReadOnly || v == NoKernel }

// Judgement is a verdict with what it's about, and what the file lists of the same kind.
type Judgement struct {
	Verdict
	What  string
	Lists []string
}

// Judge compares a call of a built-in tool with what a host's file lists. The core decides by it
// and the runner refuses by it. Commands always need a person, so for them only a no counts.
func Judge(l domain.HostList, tool string, arg func(string) string) Judgement {
	t, ok := Builtins[tool]
	if !ok || tool == "shell" {
		return Judgement{}
	}
	j := judge(l, t, arg)
	switch {
	case domain.IsCommand(tool) && !j.Never():
		return Judgement{}
	case t.Class.Acts() && !j.Never() && !Matches(l.Tools, tool):
		return Judgement{Verdict: SwitchedOff, What: tool, Lists: l.Tools}
	}
	return j
}

func judge(l domain.HostList, t Tool, arg func(string) string) Judgement {
	if strings.HasPrefix(t.Name, "kube_") {
		return judgeKube(l, t, arg)
	}
	on := func(listed bool, what string, lists []string) Judgement {
		if listed {
			return Judgement{What: what, Lists: lists}
		}
		return Judgement{Verdict: Unlisted, What: what, Lists: lists}
	}
	if container := arg("container"); container != "" {
		readOnly := Matches(l.ReadOnlyContainers, container)
		if t.Class.Acts() && readOnly {
			return Judgement{Verdict: ReadOnly, What: container}
		}
		listed := readOnly || Matches(l.Containers, container) || t.Name == "docker_inspect" && Matches(l.CommandContainers, container)
		// The runner answers an ID with the name to use.
		return on(listed || containerID.MatchString(container), container, slices.Concat(l.Containers, l.ReadOnlyContainers))
	}
	switch t.Name {
	case "journal", "systemd_status", "systemd_restart":
		unit := arg("unit")
		if t.Name == "journal" && unit == "boots" {
			return Judgement{}
		}
		if t.Name == "journal" && unit == "kernel" {
			if l.Kernel != nil && !*l.Kernel {
				return Judgement{Verdict: NoKernel, What: "The kernel's log"}
			}
			return on(l.Kernel != nil, "The kernel's log", l.Units)
		}
		unit = UnitName(unit)
		readOnly := UnitMatches(l.ReadOnlyUnits, unit)
		if t.Class.Acts() && readOnly {
			return Judgement{Verdict: ReadOnly, What: unit}
		}
		return on(readOnly || UnitMatches(l.Units, unit), unit, slices.Concat(l.Units, l.ReadOnlyUnits))
	case "read_file", "list_dir":
		name := arg("path")
		return on(Beneath(l.Paths, trimSlash(name)), name, l.Paths)
	case "smart_status":
		return on(Beneath(l.Paths, arg("device")), arg("device"), l.Paths)
	case "compose_up":
		return on(slices.Contains(l.Projects, arg("project")), arg("project"), l.Projects)
	case "tcp_check":
		// The runner says what's wrong with an address that isn't one.
		return on(!validAddress(arg("address")) || AllowsNetwork(l.Network, arg("address")), arg("address"), l.Network)
	case "http_check":
		u, err := url.Parse(arg("url"))
		if err != nil {
			return Judgement{}
		}
		address, err := URLAddress(u)
		return on(err != nil || !validAddress(address) || AllowsNetwork(l.Network, address), address, l.Network)
	}
	return Judgement{}
}

func judgeKube(l domain.HostList, t Tool, arg func(string) string) Judgement {
	ns := arg("namespace")
	switch {
	case slices.Contains(l.Namespaces, "*"):
		return Judgement{}
	case arg("kind") == "nodes":
		ns = "The list of nodes"
	case ns == "" && (t.Name != "kube_get" || len(l.Namespaces) > 0):
		return Judgement{} // the runner lists the allowed ones, or says that it needs one
	case ns == "":
		ns = "Every namespace"
	case slices.Contains(l.Namespaces, ns):
		return Judgement{}
	}
	return Judgement{Verdict: Unlisted, What: ns, Lists: l.Namespaces}
}

var containerID = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

func trimSlash(name string) string {
	if len(name) > 1 {
		return strings.TrimSuffix(name, "/")
	}
	return name
}

// Beneath reports whether a clean path is one of these directories or below one.
func Beneath(dirs []string, name string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool {
		rel, err := filepath.Rel(dir, name)
		return err == nil && filepath.IsLocal(rel) && filepath.Clean(name) == name
	})
}

// Matches reports whether one of these patterns fits a whole name.
func Matches(list []string, s string) bool {
	return slices.ContainsFunc(list, func(pattern string) bool {
		ok, _ := path.Match(pattern, s)
		return ok
	})
}

// UnitMatches lets a list call a unit nginx. Its full name is nginx.service.
func UnitMatches(list []string, unit string) bool {
	short, service := strings.CutSuffix(unit, ".service")
	return Matches(list, unit) || service && UnitName(short) == unit && Matches(list, short)
}

func validAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	n, numErr := strconv.ParseUint(port, 10, 16)
	return err == nil && numErr == nil && n != 0 && host != "" && !strings.ContainsAny(host, "/%@\\")
}

// AllowsNetwork reports whether a list of hosts with ports has this one.
func AllowsNetwork(list []string, address string) bool {
	if !validAddress(address) {
		return false
	}
	host, port, _ := net.SplitHostPort(address)
	return slices.ContainsFunc(list, func(target string) bool {
		h, p, err := net.SplitHostPort(target)
		return err == nil && p == port && (strings.EqualFold(h, host) || domain.Glob(h, host))
	})
}

// URLAddress is the host and port that a URL reaches.
func URLAddress(u *url.URL) (string, error) {
	if u.User != nil || u.Opaque != "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("only plain http and https URLs without credentials are allowed")
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

func ValidPattern(p string) bool {
	_, err := path.Match(p, "")
	return err == nil && p != ""
}

// CheckHostList refuses a list that a frame has no room for, or that nothing could be compared with.
func CheckHostList(l domain.HostList) error {
	data, err := json.Marshal(l)
	if err != nil || len(data) > MaxHostList {
		return errors.New("the lists in the configuration are too long to send. Use fewer, wider patterns")
	}
	for _, p := range slices.Concat(l.Tools, l.Containers, l.Units, l.ReadOnlyContainers, l.ReadOnlyUnits, l.CommandContainers) {
		if !ValidPattern(p) {
			return errors.New("invalid pattern in the host's list")
		}
	}
	return nil
}

// Asking returns what a runner's file lists, and the revision that a call outside it has to carry.
// ok is false for a runner that refuses everything else.
func Asking(tools []domain.ToolSpec) (list domain.HostList, revision string, ok bool) {
	i := slices.IndexFunc(tools, func(t domain.ToolSpec) bool { return t.Name == AskTool && t.Lists != nil })
	if i < 0 {
		return list, "", false
	}
	return *tools[i].Lists, tools[i].ScriptRevision, true
}
