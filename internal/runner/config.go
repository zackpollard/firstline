// Package runner runs locally allowed tools on behalf of a Firstline core.
package runner

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

type script struct {
	Command []string         `yaml:"command"`
	Class   domain.ToolClass `yaml:"class"`
}

type config struct {
	Tools struct {
		Enable  []string `yaml:"enable"`
		Disable []string `yaml:"disable"`
	} `yaml:"tools"`
	Containers []string          `yaml:"containers"`
	Units      []string          `yaml:"units"`
	Paths      []string          `yaml:"paths"`
	Network    []string          `yaml:"network"`
	Projects   []string          `yaml:"projects"`
	Scripts    map[string]script `yaml:"scripts"`
	Shell      struct {
		Allow []string `yaml:"allow"`
	} `yaml:"shell"`
	commands []*regexp.Regexp
}

func loadConfig(file string) (config, error) {
	var c config
	if file == "" {
		return c, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return c, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return c, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data), yaml.Strict())
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return c, errors.New("invalid runner YAML or unknown setting")
	}
	if err := dec.Decode(new(config)); !errors.Is(err, io.EOF) {
		return c, errors.New("expected a single runner configuration")
	}
	for _, list := range [][]string{c.Tools.Enable, c.Tools.Disable, c.Containers, c.Units, c.Network} {
		for _, p := range list {
			if _, err := path.Match(p, ""); err != nil || p == "" {
				return c, errors.New("invalid allowlist pattern")
			}
		}
	}
	for _, list := range [][]string{c.Paths, c.Projects} {
		for _, dir := range list {
			if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
				return c, errors.New("paths and projects must be clean absolute paths")
			}
		}
	}
	for _, expr := range c.Shell.Allow {
		re, err := domain.WholeMatch(expr)
		if err != nil {
			return c, errors.New("invalid shell allow expression")
		}
		c.commands = append(c.commands, re)
	}
	if len(c.Scripts) > runnerproto.MaxScripts {
		return c, errors.New("too many runner scripts")
	}
	for name, s := range c.Scripts {
		if _, ok := runnerproto.Script(name, s.Class); !ok || len(s.Command) == 0 || s.Command[0] == "" {
			return c, errors.New("invalid script name, class or command")
		}
	}
	return c, nil
}

func matches(list []string, s string) bool {
	return slices.ContainsFunc(list, func(pattern string) bool {
		ok, _ := path.Match(pattern, s)
		return ok
	})
}

func (c config) enabled(name string) bool {
	if matches(c.Tools.Disable, name) {
		return false
	}
	if strings.HasPrefix(name, "script_") {
		_, ok := c.Scripts[strings.TrimPrefix(name, "script_")]
		return ok
	}
	t, ok := runnerproto.Builtins[name]
	return ok && (t.Class == domain.ClassRead || matches(c.Tools.Enable, name))
}

type host struct {
	root       string
	socket     string
	configFile string
}

func newHost(root, file string) host {
	if root == "" {
		root = "/"
	}
	socket := filepath.Join(root, "run/docker.sock")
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
	if strings.HasPrefix(name, "docker_") {
		return len(c.Containers) > 0 && isSocket(h.socket)
	}
	switch name {
	case "http_check", "tcp_check":
		return len(c.Network) > 0
	case "list_dir", "read_file":
		return len(c.Paths) > 0
	case "compose_up":
		return installed("docker") && len(c.Projects) > 0
	case "journal":
		return installed("journalctl") && len(c.Units) > 0
	case "systemd_restart", "systemd_failed", "systemd_status":
		return installed("systemctl") && len(c.Units) > 0
	case "zfs_status":
		return installed("zpool")
	case "smart_status":
		return installed("smartctl") && len(c.Paths) > 0
	case "shell":
		return installed("/bin/sh") && len(c.commands) > 0
	case "host_info", "processes":
		_, err := os.Stat(filepath.Join(h.root, "proc/uptime"))
		return err == nil
	}
	return true
}
