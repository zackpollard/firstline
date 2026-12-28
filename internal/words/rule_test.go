package words

import (
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/policy"
)

func TestRulesInWords(t *testing.T) {
	type args = map[string]string
	pattern := func(name string, values ...string) string {
		t.Helper()
		p, err := policy.Expand(name, values)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	five, one := 5, 1
	for want, r := range map[string]domain.PolicyRule{
		"Run “zpool status …” on any host, up to 5 times per incident, without asking": {
			Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": pattern("command", "zpool status {name}"), "container": ""}, MaxPerIncident: &five},
		"Run true inside photos-web or photos-worker on nas, once per incident, without asking": {
			Tools: []string{"run_command"}, Runners: []string{"nas"}, Args: args{"command": "true", "container": pattern("container", "photos-web", "photos-worker")}, MaxPerIncident: &one},
		"Run anything that fits “rm app\\.(lock|pid)”, also inside containers on any host, without asking": {
			Tools: []string{"run_command"}, Runners: []string{"*"}, Args: args{"command": `rm app\.(lock|pid)`}},
		"Read the log of photos-web or photos-worker, or look at the container photos-web or photos-worker, on nas or web-1, without asking": {
			Tools: []string{"docker_logs", "docker_inspect"}, Runners: []string{"nas", "web-1"}, Args: args{"container": pattern("container", "photos-web", "photos-worker")}},
		"Read the file “/etc/…” on any host, without asking": {
			Tools: []string{"read_file"}, Runners: []string{"*"}, Args: args{"path": pattern("path", "/etc/{name}")}},
		"Restart anything on any host, without asking": {Tools: []string{"docker_restart"}},
		"Restart “photos-…” on any host, up to 5 times per incident for each of them, without asking": {
			Tools: []string{"docker_restart"}, Runners: []string{"*"}, Args: args{"container": pattern("container", "photos-{name}")}, MaxPerIncident: &five},
		"Restart photos on nas or web-1, once per incident for each of them, without asking": {
			Tools: []string{"docker_restart"}, Runners: []string{"nas", "web-1"}, Args: args{"container": "photos"}, MaxPerIncident: &one},
		"Restart photos on nas, once per incident, without asking": {
			Tools: []string{"docker_restart"}, Runners: []string{"nas"}, Args: args{"container": "photos"}, MaxPerIncident: &one},
		"Restart web with kind deployments and namespace anything on nas, once per incident for each of them, without asking": {
			Tools: []string{"kube_rollout_restart"}, Runners: []string{"nas"}, Args: args{"name": "web", "kind": "deployments", "namespace": ".*"}, MaxPerIncident: &one},
		"Restart web with kind deployments and namespace apps on nas, once per incident, without asking": {
			Tools: []string{"kube_rollout_restart"}, Runners: []string{"nas"}, Args: args{"name": "web", "kind": "deployments", "namespace": "apps"}, MaxPerIncident: &one},
		"Connect web to the network edge on nas, without asking": {
			Tools: []string{"docker_network_connect"}, Runners: []string{"nas"}, Args: args{"container": "web", "network": "edge"}},
		"Change “docs/…” or “apps/photos.yaml” in infra and merge that, without asking": {
			Tools: []string{"propose_change"}, Args: args{"repository": "infra", "files": pattern("files", "docs/{name}", "apps/photos.yaml")}},
		"Read the log of the pod “web-…” with namespace apps on any host, when it's about photos, without asking": {
			Tools: []string{"kube_logs"}, Runners: []string{"*"}, Components: []string{"photos"}, Args: args{"pod": pattern("pod", "web-{name}"), "namespace": "apps"}},
		"Run the script tidy with folder “/srv/a” and mode anything on nas, without asking": {
			Tools: []string{"script_tidy"}, Runners: []string{"nas"}, Args: args{"folder": "/srv/a", "mode": ".*"}},
		"Grow volume through storage with name photos and size “no more”, without asking": {
			Tools: []string{"storage__grow_volume"}, Args: args{"name": "photos", "size": "no more"}},
	} {
		if got := Rule(r); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	// A line break can't make it look like two rules, and a secret stays one.
	if got := Rule(domain.PolicyRule{Tools: []string{"read_file"}, Args: args{"path": "/a\n\u202eb password=plantedsensitivevalue"}}); got != "Read the file “/a\\u000a\\u202eb password=[redacted] on any host, without asking" {
		t.Error(got)
	}
}
