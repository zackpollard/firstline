// Package runner runs locally allowed tools on behalf of a Firstline core.
package runner

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

type script struct {
	Description string                           `yaml:"description"`
	Args        map[string]runnerproto.ScriptArg `yaml:"args"`
	Command     []string                         `yaml:"command"`
	Class       domain.ToolClass                 `yaml:"class"`
	Timeout     *string                          `yaml:"timeout"`
	limit       time.Duration
}

type config struct {
	Commands struct {
		Containers []string `yaml:"containers"`
		Host       *bool    `yaml:"host"`
		Docker     *bool    `yaml:"docker"`
		Networks   []string `yaml:"networks"`
	} `yaml:"commands"`
	// AskForTheRest lets a person approve what this file doesn't list. What it says no to stays so.
	AskForTheRest bool `yaml:"ask_for_the_rest"`
	revision      string
	Kernel        *bool `yaml:"kernel"`
	Monitors      bool  `yaml:"monitors"`
	ReadOnly      struct {
		Containers []string `yaml:"containers"`
		Units      []string `yaml:"units"`
	} `yaml:"read_only"`
	Tools struct {
		Enable  []string `yaml:"enable"`
		Disable []string `yaml:"disable"`
	} `yaml:"tools"`
	Namespaces []string          `yaml:"namespaces"`
	Containers []string          `yaml:"containers"`
	Units      []string          `yaml:"units"`
	Paths      []string          `yaml:"paths"`
	Network    []string          `yaml:"network"`
	Projects   []string          `yaml:"projects"`
	Requests   []string          `yaml:"requests"`
	Scripts    map[string]script `yaml:"scripts"`
	Shell      struct {
		Allow []string `yaml:"allow"`
	} `yaml:"shell"`
	commands []*regexp.Regexp

	asks     bool // it was agreed with this core
	approved struct{ path, address, project string }
}

func loadConfig(file string) (config, error) {
	var c config
	if file == "" {
		return c, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return c, fmt.Errorf("read the runner configuration: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return c, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data), yaml.Strict())
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return c, fmt.Errorf("%s: %s", file, yaml.FormatError(err, false, false))
	}
	if err := dec.Decode(new(config)); !errors.Is(err, io.EOF) {
		return c, fmt.Errorf("%s: it must hold a single YAML document", file)
	}
	if err := c.check(); err != nil {
		return c, fmt.Errorf("%s: %w", file, err)
	}
	c.revision = id.Hash(string(data))
	return c, nil
}

func (c *config) check() error {
	for setting, list := range map[string][]string{
		"tools.enable": c.Tools.Enable, "tools.disable": c.Tools.Disable,
		"commands.containers": c.Commands.Containers, "containers": c.Containers, "units": c.Units,
		"read_only.units": c.ReadOnly.Units, "read_only.containers": c.ReadOnly.Containers,
	} {
		for _, p := range list {
			if !runnerproto.ValidPattern(p) {
				return fmt.Errorf("%s: %q isn't a valid pattern", setting, p)
			}
		}
	}
	for _, ns := range c.Namespaces {
		if ns != "*" && (len(ns) > 63 || !namespaceName.MatchString(ns)) {
			return fmt.Errorf("namespaces: %q must be a namespace name or *", ns)
		}
	}
	for _, target := range c.Network {
		host, port, err := net.SplitHostPort(target)
		n, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || portErr != nil || n == 0 || !runnerproto.ValidPattern(host) {
			return fmt.Errorf("network: %q must be a host and a port number, such as db.internal:5432", target)
		}
	}
	if c.AskForTheRest {
		if err := runnerproto.CheckHostList(c.list()); err != nil {
			return fmt.Errorf("ask_for_the_rest: %w", err)
		}
	}
	if len(c.Requests) > runnerproto.MaxRequests {
		return fmt.Errorf("requests: there are %d, and %d is the most", len(c.Requests), runnerproto.MaxRequests)
	}
	for i, address := range c.Requests {
		origin, err := exchange.Origin(address)
		u, _ := url.Parse(address)
		if err != nil || u.Path+u.RawQuery+u.Fragment != "" {
			return fmt.Errorf("requests: %q must be http:// or https:// with an exact host and maybe a port, such as http://app:8080", address)
		}
		c.Requests[i] = origin
	}
	for setting, list := range map[string][]string{"paths": c.Paths, "projects": c.Projects} {
		for _, dir := range list {
			if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
				return fmt.Errorf("%s: %q must be a clean absolute path, such as /srv/app", setting, dir)
			}
		}
	}
	for _, expr := range c.Shell.Allow {
		re, err := domain.WholeMatch(expr)
		if err != nil {
			return fmt.Errorf("shell.allow: %w", err)
		}
		c.commands = append(c.commands, re)
	}
	if len(c.Scripts) > runnerproto.MaxScripts {
		return fmt.Errorf("scripts: there are %d, and %d is the most", len(c.Scripts), runnerproto.MaxScripts)
	}
	details := map[string]runnerproto.ScriptDetails{}
	for name, s := range c.Scripts {
		s.limit = runnerproto.DefaultScriptTimeout
		if s.Timeout != nil {
			limit, err := time.ParseDuration(*s.Timeout)
			if err != nil || limit < time.Millisecond || limit > runnerproto.MaxScriptTimeout || limit%time.Millisecond != 0 {
				return fmt.Errorf("scripts.%s.timeout must be a duration from 1ms to 15m in whole milliseconds", name)
			}
			s.limit = limit
		}
		if len(s.Command) == 0 || s.Command[0] == "" {
			return fmt.Errorf("scripts: %s needs a command", name)
		}
		if _, ok := runnerproto.Script(name, domain.ClassRead); !ok {
			return fmt.Errorf("scripts: %q must be up to 40 lowercase letters, digits, _ and -", name)
		}
		t, ok := runnerproto.Script(name, s.Class)
		if !ok {
			return fmt.Errorf("scripts: the class of %s must be read, operate, write or dangerous", name)
		}
		if _, err := s.details().Define(t); err != nil {
			return fmt.Errorf("scripts.%s: %w", name, err)
		}
		if _, err := s.expand(nil); err != nil {
			return fmt.Errorf("scripts.%s: %w", name, err)
		}
		c.Scripts[name] = s
		details[name] = s.details()
	}
	if data, err := json.Marshal(details); err != nil || len(data) > runnerproto.MaxScriptDetails {
		return fmt.Errorf("scripts: their descriptions and arguments take %d KiB together, and %d is the most", len(data)>>10, runnerproto.MaxScriptDetails>>10)
	}
	return nil
}

// requests are the addresses that named requests may go to.
func (c config) requests() []string {
	if runnerproto.Matches(c.Tools.Disable, runnerproto.RequestTool) {
		return nil
	}
	return c.Requests
}

func on(setting *bool) bool { return setting != nil && *setting }

// list is what runs without anybody's approval, as far as this file is concerned.
func (c config) list() domain.HostList {
	return domain.HostList{
		Tools: c.Tools.Enable, Containers: c.Containers, Units: c.Units, Paths: c.Paths, Network: c.Network,
		Projects: c.Projects, Namespaces: c.Namespaces, Kernel: c.Kernel,
		ReadOnlyContainers: c.ReadOnly.Containers, ReadOnlyUnits: c.ReadOnly.Units, CommandContainers: c.Commands.Containers,
	}
}

// open is the host as it is with a person's approval: everything that the file doesn't rule out. It's
// only for what to offer. A call runs with what including adds.
func (c config) open() config {
	yes, all := true, []string{"*"}
	c.Containers, c.Units, c.Paths, c.Network, c.Projects, c.Namespaces = all, all, []string{"/"}, []string{"*:1"}, []string{"/"}, all
	c.Commands.Containers, c.Commands.Networks = all, all
	c.Commands.Host, c.Commands.Docker, c.Kernel = cmp.Or(c.Commands.Host, &yes), cmp.Or(c.Commands.Docker, &yes), cmp.Or(c.Kernel, &yes)
	c.Tools.Enable = slices.Clone(c.Tools.Enable)
	for name, t := range runnerproto.Builtins {
		if t.Class.Acts() && name != "shell" {
			c.Tools.Enable = append(c.Tools.Enable, name)
		}
	}
	return c
}

// including also lists what one approved call names, and nothing else.
func (c config) including(tool string, a runnerproto.Arguments) config {
	yes := true
	with := func(list []string, name string) []string { return append(slices.Clone(list), name) }
	c.Tools.Enable = with(c.Tools.Enable, tool)
	container, unit := a.String("container"), a.String("unit")
	switch {
	case strings.HasPrefix(tool, "kube_"):
		c.Namespaces = []string{"*"} // the call says which one
	case tool == "run_command" && container == "":
		c.Commands.Host = cmp.Or(c.Commands.Host, &yes)
	case domain.IsCommand(tool):
		c.Commands.Containers = with(c.Commands.Containers, container)
		c.Commands.Networks = with(c.Commands.Networks, a.String("network"))
		c.Commands.Docker = cmp.Or(c.Commands.Docker, &yes)
	case container != "":
		c.Containers = with(c.Containers, container)
	case tool == "journal" && unit == "kernel":
		c.Kernel = cmp.Or(c.Kernel, &yes)
	case unit != "":
		c.Units = with(c.Units, runnerproto.UnitName(unit))
	case tool == "smart_status":
		c.Paths = with(c.Paths, a.String("device"))
	case tool == "compose_up":
		c.approved.project = a.String("project")
	case tool == "tcp_check":
		c.approved.address = a.String("address")
	case tool == "http_check":
		if u, err := url.Parse(a.String("url")); err == nil {
			c.approved.address, _ = runnerproto.URLAddress(u)
		}
	default:
		c.approved.path = a.String("path")
	}
	return c
}

func (c config) enabled(name string) bool {
	if runnerproto.Matches(c.Tools.Disable, name) {
		return false
	}
	if name == "docker_network_connect" {
		return len(c.Commands.Containers) > 0 && on(c.Commands.Docker) && len(c.Commands.Networks) > 0
	}
	if name == "run_command" {
		return on(c.Commands.Host) || len(c.Commands.Containers) > 0
	}
	if strings.HasPrefix(name, "script_") {
		_, ok := c.Scripts[strings.TrimPrefix(name, "script_")]
		return ok
	}
	t, ok := runnerproto.Builtins[name]
	return ok && (t.Class == domain.ClassRead || runnerproto.Matches(c.Tools.Enable, name))
}

type host struct {
	cluster    *kubeClient
	root       string
	socket     string
	configFile string
}

// newHost finds the Docker socket, unless the operator says where it is.
func newHost(root, file, socket string) host {
	if root == "" {
		root = "/"
	}
	if socket != "" {
		return host{root: root, socket: socket, configFile: file}
	}
	socket = filepath.Join(root, "run/docker.sock")
	if !isSocket(socket) {
		socket = filepath.Join(root, "var/run/docker.sock")
		if !isSocket(socket) {
			socket = "/var/run/docker.sock"
		}
	}
	return host{root: root, socket: socket, configFile: file}
}

func isSocket(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

func installed(name string) bool { _, err := exec.LookPath(name); return err == nil }

func (h host) available(c config, name string) bool {
	if !c.enabled(name) {
		return false
	}
	if strings.HasPrefix(name, "script_") {
		return installed(c.Scripts[strings.TrimPrefix(name, "script_")].Command[0])
	}
	if strings.HasPrefix(name, "kube_") {
		return h.cluster != nil && len(c.Namespaces) > 0
	}
	read := !runnerproto.Builtins[name].Class.Acts()
	if name == "docker_network_connect" || (name == "docker_inspect" || name == "docker_list") && len(c.Commands.Containers) > 0 {
		return isSocket(h.socket)
	}
	if strings.HasPrefix(name, "docker_") {
		return (len(c.Containers) > 0 || read && len(c.ReadOnly.Containers) > 0) && isSocket(h.socket)
	}
	switch name {
	case "http_check", "tcp_check":
		return len(c.Network) > 0
	case "list_dir", "read_file":
		return len(c.Paths) > 0
	case "compose_up":
		return installed("docker") && len(c.Projects) > 0
	case "journal":
		return installed("journalctl") && (on(c.Kernel) || len(c.Units)+len(c.ReadOnly.Units) > 0)
	case "systemd_restart", "systemd_failed", "systemd_status":
		return installed("systemctl") && (len(c.Units) > 0 || read && len(c.ReadOnly.Units) > 0)
	case "zfs_status":
		_, err := os.Stat(filepath.Join(h.root, "proc/spl/kstat/zfs"))
		return installed("zpool") || err == nil
	case "smart_status":
		return installed("smartctl") && len(c.Paths) > 0
	case "run_command":
		return on(c.Commands.Host) && installed("/bin/sh") || len(c.Commands.Containers) > 0 && isSocket(h.socket)
	case "shell":
		return installed("/bin/sh") && len(c.commands) > 0
	case "host_info", "processes":
		_, err := os.Stat(filepath.Join(h.root, "proc/uptime"))
		return err == nil
	}
	return true
}

var placeholder = regexp.MustCompile(`\{([a-z0-9_-]+)\}`)

func (s script) details() runnerproto.ScriptDetails {
	data, _ := json.Marshal([]any{s.Command, s.Class, s.Description, s.Args})
	return runnerproto.ScriptDetails{Description: s.Description, Args: s.Args, Revision: id.Hash(string(data))}
}

func (s script) expand(args runnerproto.Arguments) ([]string, error) {
	used := map[string]bool{}
	argv := slices.Clone(s.Command)
	for i, word := range argv {
		if strings.ContainsAny(placeholder.ReplaceAllString(word, ""), "{}") {
			return nil, fmt.Errorf("invalid placeholder in command element %d", i)
		}
		var err error
		argv[i] = placeholder.ReplaceAllStringFunc(word, func(token string) string {
			name := token[1 : len(token)-1]
			arg, ok := s.Args[name]
			if !ok || i == 0 {
				err = fmt.Errorf("unexpected placeholder %s", token)
				return ""
			}
			used[name] = true
			if _, set := args[name]; !set && arg.Default != nil {
				return *arg.Default
			}
			return args.String(name)
		})
		if err != nil {
			return nil, err
		}
	}
	for name := range s.Args {
		if !used[name] {
			return nil, fmt.Errorf("missing placeholder for %s", name)
		}
	}
	return argv, nil
}
