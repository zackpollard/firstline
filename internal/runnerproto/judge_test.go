package runnerproto

import (
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestWhatAHostLists(t *testing.T) {
	yes, no := true, false
	l := domain.HostList{
		Tools: []string{"docker_restart", "systemd_*", "kube_delete_pod"}, Containers: []string{"web", "app-*"}, Units: []string{"nginx", "app-*.timer"},
		Paths: []string{"/srv", "/dev/sda"}, Network: []string{"db.internal:5432", "*.example.com:443"}, Projects: []string{"/srv/app"}, Namespaces: []string{"apps"},
		ReadOnlyContainers: []string{"db"}, ReadOnlyUnits: []string{"postgresql"}, CommandContainers: []string{"worker"},
	}
	type args = map[string]string
	for _, tc := range []struct {
		tool string
		args args
		want Verdict
		what string
	}{
		{"docker_logs", args{"container": "web"}, Listed, "web"},
		{"docker_logs", args{"container": "app-1"}, Listed, "app-1"},
		{"docker_logs", args{"container": "db"}, Listed, "db"},
		{"docker_logs", args{"container": "worker"}, Unlisted, "worker"},
		{"docker_inspect", args{"container": "worker"}, Listed, "worker"},
		{"docker_inspect", args{"container": "mail"}, Unlisted, "mail"},
		{"docker_logs", args{"container": "0123456789ab"}, Listed, "0123456789ab"},
		{"docker_restart", args{"container": "web"}, Listed, "web"},
		{"docker_restart", args{"container": "mail"}, Unlisted, "mail"},
		{"docker_restart", args{"container": "db"}, ReadOnly, "db"},
		{"docker_stop", args{"container": "web"}, SwitchedOff, "docker_stop"},
		{"docker_stop", args{"container": "db"}, ReadOnly, "db"},
		{"docker_list", nil, Listed, ""},
		{"host_info", nil, Listed, ""},
		{"systemd_status", args{"unit": "nginx"}, Listed, "nginx.service"},
		{"systemd_status", args{"unit": "nginx.service"}, Listed, "nginx.service"},
		{"systemd_status", args{"unit": "sshd"}, Unlisted, "sshd.service"},
		{"systemd_restart", args{"unit": "postgresql"}, ReadOnly, "postgresql.service"},
		{"journal", args{"unit": "postgresql"}, Listed, "postgresql.service"},
		{"journal", args{"unit": "boots"}, Listed, ""},
		{"journal", args{"unit": "kernel"}, Unlisted, "The kernel's log"},
		{"read_file", args{"path": "/srv/app/config"}, Listed, "/srv/app/config"},
		{"list_dir", args{"path": "/srv/"}, Listed, "/srv/"},
		{"read_file", args{"path": "/srv2/a"}, Unlisted, "/srv2/a"},
		{"read_file", args{"path": "/srv/../etc/shadow"}, Unlisted, "/srv/../etc/shadow"},
		{"smart_status", args{"device": "/dev/sda"}, Listed, "/dev/sda"},
		{"smart_status", args{"device": "/dev/sdb"}, Unlisted, "/dev/sdb"},
		{"tcp_check", args{"address": "DB.internal:5432"}, Listed, "DB.internal:5432"},
		{"tcp_check", args{"address": "db.internal:22"}, Unlisted, "db.internal:22"},
		{"tcp_check", args{"address": "nonsense"}, Listed, "nonsense"},
		{"http_check", args{"url": "https://www.example.com/health"}, Listed, "www.example.com:443"},
		{"http_check", args{"url": "http://www.example.com/"}, Unlisted, "www.example.com:80"},
		{"http_check", args{"url": "http://user:pass@other/"}, Listed, ""}, // the runner refuses it whoever approves
		{"http_check", args{"url": "http://[::1]:8080/"}, Unlisted, "[::1]:8080"},
		{"compose_up", args{"project": "/srv/app"}, SwitchedOff, "compose_up"},
		{"kube_get", args{"kind": "pods"}, Listed, ""},
		{"kube_get", args{"kind": "pods", "namespace": "apps"}, Listed, ""},
		{"kube_get", args{"kind": "pods", "namespace": "kube-system"}, Unlisted, "kube-system"},
		{"kube_get", args{"kind": "nodes"}, Unlisted, "The list of nodes"},
		{"kube_logs", args{"pod": "a", "namespace": "other", "container": "web"}, Unlisted, "other"},
		{"kube_delete_pod", args{"pod": "a", "namespace": "apps"}, Listed, ""},
		{"kube_rollout_restart", args{"kind": "deployments", "name": "a", "namespace": "apps"}, SwitchedOff, "kube_rollout_restart"},
		// These ask whatever is listed, so only a no counts.
		{"run_command", args{"command": "true"}, Listed, ""},
		{"run_command", args{"command": "true", "container": "mail"}, Listed, ""},
		{"run_command", args{"command": "true", "container": "db"}, ReadOnly, "db"},
		{"docker_network_connect", args{"container": "db", "network": "edge"}, ReadOnly, "db"},
		{"shell", args{"command": "true"}, Listed, ""},
		{"script_tidy", nil, Listed, ""},
	} {
		got := Judge(l, tc.tool, func(name string) string { return tc.args[name] })
		if got.Verdict != tc.want || got.What != tc.what {
			t.Errorf("%s %v: %d %q, want %d %q", tc.tool, tc.args, got.Verdict, got.What, tc.want, tc.what)
		}
	}
	kernel := func(name string) string { return map[string]string{"unit": "kernel"}[name] }
	l.Kernel = &yes
	if got := Judge(l, "journal", kernel); got.Verdict != Listed {
		t.Error("the kernel's log is listed", got)
	}
	l.Kernel = &no
	if got := Judge(l, "journal", kernel); got.Verdict != NoKernel || got.Asks() || !got.Never() {
		t.Error("the kernel's log is ruled out", got)
	}
	if got := Judge(domain.HostList{}, "kube_get", func(name string) string { return map[string]string{"kind": "pods"}[name] }); got.Verdict != Unlisted {
		t.Error("every namespace without asking", got)
	}
}

func TestCheckHostList(t *testing.T) {
	for name, tc := range map[string]struct {
		list domain.HostList
		ok   bool
	}{
		"empty":       {domain.HostList{}, true},
		"fits":        {domain.HostList{Paths: []string{strings.Repeat("a", MaxHostList-100)}}, true},
		"too long":    {domain.HostList{Paths: []string{strings.Repeat("a", MaxHostList)}}, false},
		"bad pattern": {domain.HostList{ReadOnlyContainers: []string{"db["}}, false},
		"no pattern":  {domain.HostList{Units: []string{""}}, false},
	} {
		if err := CheckHostList(tc.list); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAReasonIsSigned(t *testing.T) {
	call := Call{ID: "one", Tool: "read_file", Class: domain.ClassRead, Args: []byte(`{}`), Revision: "r"}
	plain := string(call.signed("host"))
	call.Reason = "to see the exports"
	approved := string(call.signed("host"))
	call.Reason = "something else"
	if plain == approved || approved == string(call.signed("host")) || !strings.Contains(approved, "firstline-command-v1") {
		t.Error("the reason isn't part of what's signed")
	}
}
