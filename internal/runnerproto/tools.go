package runnerproto

import (
	"encoding/json"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

type Tool struct {
	domain.ToolSpec
	Timeout  time.Duration
	inputs   map[string]property
	required []string
}

type property struct {
	Description string   `json:"description,omitempty"`
	Default     *string  `json:"default,omitempty"`
	Type        string   `json:"type"`
	Pattern     string   `json:"pattern,omitempty"`
	MaxLength   int      `json:"maxLength,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Minimum     *int     `json:"minimum,omitempty"`
	Maximum     *int     `json:"maximum,omitempty"`
	MaxItems    int      `json:"maxItems,omitempty"`
	Items       *items   `json:"items,omitempty"`
}

// items is what a list holds: objects that have to have all their fields.
type items struct {
	Type       string              `json:"type"`
	Properties map[string]property `json:"properties"`
	Required   []string            `json:"required"`
	Additional bool                `json:"additionalProperties"`
}

// storeKeys is the argument for keys from these stores.
func storeKeys(stores []string) property {
	from := choice(stores...)
	return property{Type: "array", MaxItems: mostSecrets, Items: &items{
		Type: "object", Required: []string{"variable", "store", "key"},
		Properties: map[string]property{"variable": text(64, variable.String()), "store": from, "key": text(LongestKey, "")},
	}}
}

func text(n int, pattern string) property {
	return property{Type: "string", MaxLength: n, Pattern: pattern}
}
func choice(v ...string) property { return property{Type: "string", Enum: v} }
func number(minimum, maximum int) property {
	return property{Type: "integer", Minimum: &minimum, Maximum: &maximum}
}

func tool(name string, class domain.ToolClass, seconds int, description, target string, inputs map[string]property, required ...string) Tool {
	if inputs == nil {
		inputs = map[string]property{}
	}
	schema := map[string]any{"type": "object", "properties": inputs, "additionalProperties": false}
	if target != "" {
		required = append([]string{target}, required...)
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	b, _ := json.Marshal(schema)
	return Tool{ToolSpec: domain.ToolSpec{Name: name, Class: class, Description: description, TargetArg: target, Schema: b}, Timeout: time.Duration(seconds) * time.Second, inputs: inputs, required: required}
}

var Builtins = builtins()

func builtins() map[string]Tool {
	type props = map[string]property
	const read = domain.ClassRead
	const operate = domain.ClassOperate
	container := text(128, `^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	unit := text(255, `^[a-zA-Z0-9][a-zA-Z0-9_.@:-]*$`)
	path := text(4096, `^/[a-zA-Z0-9_./+@ -]*$`)
	containers := props{"container": container}
	units := props{"unit": unit}
	logs := func(key string, p property) props {
		return props{key: p, "tail": number(1, 5000), "since": text(64, ""), "grep": text(256, "")}
	}
	journal := logs("unit", unit)
	journal["boot"] = number(-100, 0)
	namespace := text(63, `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	object := text(253, `^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	kind := choice("pods", "deployments", "statefulsets", "daemonsets", "jobs", "nodes", "events", "services", "ingresses")
	podLogs := logs("pod", object)
	podLogs["namespace"], podLogs["container"], podLogs["previous"] = namespace, namespace, property{Type: "boolean"}
	tools := []Tool{
		tool("kube_get", read, 20, "List Kubernetes objects and their conditions. Omit namespace for all allowed namespaces. Nodes need cluster-wide access and no namespace.", "kind", props{"kind": kind, "namespace": namespace}),
		tool("kube_describe", read, 20, "Describe one Kubernetes object and its recent events. Give its namespace unless it is a node. Omits environment values and annotations.", "name", props{"kind": kind, "namespace": namespace, "name": object}, "kind"),
		tool("kube_logs", read, 20, "Read a pod's logs. Choose a container if there are several. Set previous for its last terminated instance. Tail defaults to 100 lines, up to 5000. Use a duration or RFC 3339 time for since. grep matches literal text.", "pod", podLogs, "namespace"),
		tool("kube_rollout_restart", operate, 30, "Request a rolling restart by updating the pod template. Check progress with kube_get.", "name", props{"kind": choice("deployments", "statefulsets", "daemonsets"), "namespace": namespace, "name": object}, "kind", "namespace"),
		tool("kube_delete_pod", operate, 30, "Delete one pod with its normal grace period. Check that a controller will replace it first.", "pod", props{"pod": object, "namespace": namespace}, "namespace"),
		tool("docker_list", read, 10, "List allowed containers by name, image, status, creation time and deployment. Read-only containers are marked. A line that ends in ... leaves details out, and docker_inspect has them. Use the name, never the ID, for all Docker tools.", "", nil),
		tool("docker_inspect", read, 10, "Check one container by name for its state, creation time, deployment, read-only flag, restart count, image, and environment variable names. Values are omitted.", "container", containers),
		tool("docker_logs", read, 15, "Read stdout and stderr once to diagnose a container. Tail defaults to 100 lines, up to 5000. Use an RFC 3339 time or duration like 10m for since. grep keeps those of the tailed lines that contain a literal text, so raise tail when searching.", "container", logs("container", container)),
		tool("docker_stats", read, 15, "Get Docker's resource use for a container, with two CPU samples a second apart, to investigate CPU or memory pressure.", "container", containers),
		tool("http_check", read, 15, "Check a listed HTTP endpoint from this host. Returns the response status for GET or HEAD without the body.", "url", props{"url": text(4096, `^https?://`), "method": choice("GET", "HEAD")}),
		tool("tcp_check", read, 10, "Test whether a listed host:port accepts a TCP connection. Sends no application data.", "address", props{"address": text(320, "")}),
		tool("host_info", read, 5, "Read host load averages, memory, uptime and kernel release to check for resource pressure.", "", nil),
		tool("disk_usage", read, 5, "Check local host filesystems for space and inode shortages. A ZFS pool has one line, with its free space.", "", nil),
		tool("processes", read, 10, "Find the busiest processes by lifetime CPU usage or resident memory. Returns up to 100 names and PIDs without command lines.", "", props{"sort": choice("cpu", "memory"), "limit": number(1, 100)}),
		tool("journal", read, 15, "Read a listed systemd unit, kernel if enabled, or boots for recent boot times and endings. Use boot -1 for the previous boot. Tail defaults to 100 lines, up to 5000. Use an RFC 3339 time or duration like 10m for since. grep keeps those of the tailed lines that contain a literal text, so raise tail when searching.", "unit", journal),
		tool("systemd_status", read, 10, "Read one listed unit's current state and recent status to diagnose a service failure.", "unit", units),
		tool("systemd_failed", read, 10, "List failed systemd units visible on this host, with read-only units marked.", "", nil),
		tool("read_file", read, 10, "Read a regular text file under a listed root. Offset and limit count bytes, up to 49152 per call.", "path", props{"path": path, "offset": number(0, 1<<50), "limit": number(1, MaxOutput)}),
		tool("list_dir", read, 10, "List up to 1000 entries in one allowed directory. Does not recurse.", "path", props{"path": path}),
		tool("zfs_status", read, 15, "Check pool health, device errors and rebuild progress from zpool status. Does not start a scrub.", "", nil),
		tool("smart_status", read, 20, "Read SMART health and attributes for one listed disk device. Does not start tests.", "device", props{"device": text(128, `^/dev/[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)}),
		tool("docker_network_connect", domain.ClassWrite, 30, "Connect one listed container to a permitted network. A container of Docker Compose gets its service's name back there. The result says what may be missing. Copy Id and Image from docker_inspect. A person approves each use, unless a rule allows it.", "container", props{"container": container, "network": container, "containerId": text(64, `^[a-f0-9]{64}$`), "image": text(71, `^sha256:[a-f0-9]{64}$`), "expected": text(300, `[^\s\x00]`)}, "network", "containerId", "image", "expected"),
		tool("docker_restart", operate, 60, "Restart a listed container to recover a stuck service. Interrupts requests and returns the Engine status. Read-only containers are refused.", "container", containers),
		tool("docker_start", operate, 30, "Start a stopped, listed container and return the Engine status. Does not create containers. Read-only containers are refused.", "container", containers),
		tool("systemd_restart", operate, 60, "Restart one listed systemd unit to recover a service. Returns command output and may interrupt requests. Read-only units are refused.", "unit", units),
		tool("docker_stop", domain.ClassWrite, 60, "Stop a listed container and return the Engine status. Leaves the service unavailable until started. Read-only containers are refused.", "container", containers),
		tool("compose_up", domain.ClassWrite, 120, "Run docker compose up -d in one listed project directory that holds a compose file. Returns command output and may recreate containers.", "project", props{"project": path}),
		// A script may take 120 seconds, and stopping it in a container another ten.
		tool("run_command", domain.ClassDangerous, 130, "Run a script with /bin/sh. Use only for what no listed tool or named request can do. A person approves each run, unless a rule allows that command. Give expected output and timeout in seconds. Never include secret values.", "command", props{"container": container, "containerId": text(64, `^[a-f0-9]{64}$`), "image": text(71, `^sha256:[a-f0-9]{64}$`), "secrets": text(1024, `^.+$`), argKeys: storeKeys(nil), "user": text(256, `^[^\x00]+$`), "command": text(1200, `^[^\x00]+$`), "expected": text(300, `[^\s\x00]`), "seconds": number(1, 120)}, "expected", "seconds"),
		tool("shell", domain.ClassDangerous, 30, "Run one locally permitted shell command, on a single line, and return combined output. Use only when no narrower tool or script can do the job.", "command", props{"command": text(4096, `^[^\x00-\x1f\x7f]+$`)}),
	}
	out := make(map[string]Tool, len(tools))
	for _, t := range tools {
		out[t.Name] = t
	}
	return out
}

// UnitName is a systemd unit's full name. As systemctl does, it takes a name without one
// of systemd's own endings for a service: the dot in php8.2-fpm doesn't make it a type.
func UnitName(name string) string {
	switch path.Ext(name) {
	case ".service", ".socket", ".device", ".mount", ".automount", ".swap", ".target", ".path", ".timer", ".slice", ".scope":
		return name
	}
	return name + ".service"
}

const (
	DefaultScriptTimeout = 5 * time.Minute
	MaxScriptTimeout     = 15 * time.Minute
)

var scriptName = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)

func Script(name string, class domain.ToolClass) (Tool, bool) {
	if !scriptName.MatchString(name) || !class.Valid() || class == domain.ClassPlatform {
		return Tool{}, false
	}
	return tool("script_"+name, class, int(DefaultScriptTimeout/time.Second), "Run the host owner's fixed script "+name+" and return combined output. Takes no arguments.", "", nil), true
}

func Timeout(name string) time.Duration {
	if name == RequestTool {
		return 25 * time.Second // the request itself stops at 20
	}
	if strings.HasPrefix(name, "script_") {
		return MaxScriptTimeout
	}
	return Builtins[name].Timeout
}

type Arguments map[string]any

func (a Arguments) String(key string) string { v, _ := a[key].(string); return v }
func (a Arguments) Int(key string, fallback int) int {
	if n, ok := a[key].(int); ok {
		return n
	}
	return fallback
}

// Arguments enforces the same small schema on the host even if the caller skipped validation.
// Takes reports whether a tool has an argument of this name.
func (t Tool) Takes(name string) bool {
	_, ok := t.inputs[name]
	return ok
}

func (t Tool) Arguments(raw []byte) (Arguments, error) {
	var obj map[string]json.RawMessage
	if !utf8.Valid(raw) || len(raw) > MaxArgs || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, domain.Invalid("args", "expected a JSON object")
	}
	out := Arguments{}
	for key, b := range obj {
		p, ok := t.inputs[key]
		if key == "_secretVersion" && t.Name == "run_command" {
			p, ok = text(64, `^[a-f0-9]{64}$`), true
		}
		if key == domain.ArgOneTimeKeys && t.Name == "run_command" {
			continue // Firstline's own, for the approval
		}
		if key == "uid" && t.Name == "run_command" {
			p, ok = text(10, `^[0-9]+$`), true
		}
		if key == "duringDeployment" && (t.Name == "docker_restart" || t.Name == "docker_stop") {
			p, ok = property{Type: "boolean"}, true
		}
		if !ok || string(b) == "null" {
			return nil, domain.Invalid("args", "unexpected argument or null value")
		}
		if p.Type == "array" {
			keys, err := parseKeys(b)
			if err != nil {
				return nil, err
			}
			out[key] = keys
			continue
		}
		if p.Type == "boolean" {
			var v bool
			if json.Unmarshal(b, &v) != nil {
				return nil, domain.Invalid(key, "must be true or false")
			}
			out[key] = v
			continue
		}
		if p.Type == "integer" {
			var n float64 // JSON Schema counts 50.0 as an integer
			if json.Unmarshal(b, &n) != nil || n != math.Trunc(n) || n < float64(*p.Minimum) || n > float64(*p.Maximum) {
				return nil, domain.Invalid(key, "must be a whole number from %d to %d", *p.Minimum, *p.Maximum)
			}
			out[key] = int(n)
			continue
		}
		var s string
		if json.Unmarshal(b, &s) != nil || strings.ContainsRune(s, 0) || p.MaxLength > 0 && utf8.RuneCountInString(s) > p.MaxLength || len(p.Enum) > 0 && !slices.Contains(p.Enum, s) {
			return nil, domain.Invalid(key, "invalid value")
		}
		if strings.HasPrefix(t.Name, "script_") && !p.accepts(s) {
			return nil, domain.Invalid(key, "invalid value")
		}
		if p.Pattern != "" && !regexp.MustCompile(p.Pattern).MatchString(s) {
			return nil, domain.Invalid(key, "invalid format")
		}
		out[key] = s
	}
	if t.Name == "run_command" {
		if err := out.apart(); err != nil {
			return nil, err
		}
		for _, key := range []string{"containerId", "image", "user"} {
			if (out.String(key) != "") != (out.String("container") != "") {
				return nil, domain.Invalid(key, "give container, containerId, image and user together")
			}
		}
	}
	for _, key := range t.required {
		if _, present := out[key]; !present || t.inputs[key].Type == "string" && out.String(key) == "" && !strings.HasPrefix(t.Name, "script_") {
			return nil, domain.Invalid(key, "is required")
		}
	}
	return out, nil
}

// WithStores lets a runner's own run_command also take keys from these stores. The runner never
// hears of them.
func WithStores(spec domain.ToolSpec, stores ...string) domain.ToolSpec {
	if len(stores) == 0 {
		return spec
	}
	return CommandSpec(&Capabilities{CommandContainers: spec.CommandContainers, CommandSecrets: spec.CommandSecrets, CommandUID: spec.CommandUID, CommandRevision: spec.ScriptRevision}, stores...)
}

// CommandSpec has only the inputs this connection can use. Its description is all Firstline's own
// words, because a model is told not to follow anybody else's. What the host allows is in the
// other fields. Keys can be asked for from the given stores, if there are any.
func CommandSpec(v *Capabilities, stores ...string) domain.ToolSpec {
	base := Builtins["run_command"]
	inputs := maps.Clone(base.inputs)
	required := slices.Clone(base.required[1:])
	description := base.Description
	delete(inputs, argKeys)
	if !v.CommandSecrets {
		delete(inputs, "secrets")
	} else {
		description += " Use secrets by name only, up to five comma-separated TOKEN=metrics-key bindings. Variables: TOKEN, PASSWORD, API_KEY, SECRET or FIRSTLINE_SECRET_ followed by uppercase letters, digits or underscores. Prefer a secret that's allowed on the host. For another one an admin has to approve each run."
	}
	if v.CommandSecrets && len(stores) > 0 {
		inputs[argKeys] = storeKeys(stores)
		description += " When no listed secret will do, look for a key with find_key and name it in keys exactly as that says. An admin has to approve that for each run too."
	}
	place := []string{"container", "containerId", "image", "user"}
	if len(v.CommandContainers) == 0 {
		for _, k := range place {
			delete(inputs, k)
		}
	} else {
		description += " Inside a container, give container, containerId, image and user from docker_inspect (Config.User, or root if empty)."
	}
	switch {
	case v.CommandUID == "":
		required = append(required, place...)
	case len(v.CommandContainers) == 0:
		description += " It runs as the runner."
	default:
		description += " Omit container to run as the runner."
	}
	spec := tool(base.Name, base.Class, int(base.Timeout/time.Second), description, base.TargetArg, inputs, required...).ToolSpec
	spec.CommandContainers = v.CommandContainers
	spec.CommandSecrets = v.CommandSecrets
	spec.CommandUID = v.CommandUID
	spec.ScriptRevision = v.CommandRevision
	return spec
}
