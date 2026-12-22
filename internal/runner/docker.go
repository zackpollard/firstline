package runner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var dockerID = regexp.MustCompile(`^[a-f0-9]{1,64}$`)

func (h host) docker(ctx context.Context, c config, name string, a runnerproto.Arguments, now time.Time, values map[string]string) (string, error) {
	if name == "docker_list" {
		data, err := h.engineJSON(ctx, "/containers/json?all=1")
		if err != nil {
			return "", err
		}
		return c.containers(data)
	}
	wanted := a.String("container")
	visible := c.visible
	switch name {
	case "docker_network_connect", "run_command":
		visible = func(s string) bool { return matches(c.Commands.Containers, s) }
	case "docker_inspect":
		visible = c.inspectable
	}
	allowed := visible(wanted)
	if !allowed && !dockerID.MatchString(wanted) {
		return "", deniedTarget("containers", c.Containers, c.ReadOnly.Containers)
	}
	data, err := h.engineJSON(ctx, "/containers/"+url.PathEscape(wanted)+"/json")
	if err != nil {
		if runnerproto.Builtins[name].Class.Acts() {
			return "", fmt.Errorf("the action didn't run, because the runner couldn't identify the container: %w", err)
		}
		return "", err
	}
	var found struct {
		ID     string `json:"Id"`
		Image  string
		Name   string
		Config struct {
			User   string
			Tty    bool
			Labels map[string]string
		}
		State struct {
			StartedAt string
			Health    struct{ Status string }
		}
	}
	if err := json.Unmarshal(data, &found); err != nil {
		return "", errors.New("the Docker Engine described the container in an unknown format")
	}
	// When no container has the name, the Engine tries it as the start of an ID, and
	// could answer with one that isn't listed here.
	actual := strings.TrimPrefix(found.Name, "/")
	if found.ID == "" || actual == "" || !visible(actual) {
		return "", deniedTarget("containers", c.Containers, c.ReadOnly.Containers)
	}
	if runnerproto.Builtins[name].Class.Acts() && (matches(c.ReadOnly.Containers, actual) || matches(c.ReadOnly.Containers, wanted)) {
		return "", fmt.Errorf("%w: check read_only.containers", errDenied)
	}
	if actual != wanted {
		return "", fmt.Errorf("use the container name %q instead of its ID", actual)
	}
	endpoint := "/containers/" + url.PathEscape(found.ID) + "/"
	switch name {
	case "run_command", "docker_network_connect":
		if ownContainer(found.ID) {
			return "", errDenied
		}
		if found.ID != a.String("containerId") || found.Image != a.String("image") {
			return "", commandFailure(runnerproto.ContainerChanged)
		}
		if name == "run_command" {
			if cmp.Or(found.Config.User, "root") != a.String("user") {
				return "", errors.New("the container user changed since approval")
			}
			return h.execScript(ctx, endpoint, a, values)
		}
		network := a.String("network")
		if !slices.Contains(c.Commands.Networks, network) {
			return "", errDenied
		}

		data, err := h.engineJSON(ctx, "/networks/"+url.PathEscape(network))
		if err != nil {
			return "", err
		}
		var target struct{ ID, Name string }
		if json.Unmarshal(data, &target) != nil || target.Name != network || len(target.ID) != 64 || !dockerID.MatchString(target.ID) {
			return "", errors.New("the Docker Engine did not return the named network")
		}
		body, _ := json.Marshal(map[string]string{"Container": found.ID})
		resp, err := h.engineRequest(ctx, http.MethodPost, "/networks/"+target.ID+"/connect", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", errors.New("the Docker Engine did not confirm the connection")
		}
		return "Connected " + actual + " to " + network, nil
	case "docker_inspect":
		return inspect(data, matches(c.ReadOnly.Containers, actual))
	case "docker_stats":
		data, err := h.engineJSON(ctx, endpoint+"stats?stream=false")
		return string(data), err
	case "docker_logs":
		q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "follow": {"0"}, "tail": {strconv.Itoa(a.Int("tail", 100))}}
		if s := a.String("since"); s != "" {
			at, err := since(s, now)
			if err != nil {
				return "", err
			}
			q.Set("since", at)
		}
		resp, err := h.engine(ctx, http.MethodGet, endpoint+"logs?"+q.Encode())
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		out, err := dockerLogs(resp.Body, found.Config.Tty, a.String("grep"))
		if err != nil && ctx.Err() != nil {
			return out, cutShort(ctx)
		}
		return out, err
	case "docker_restart", "docker_start", "docker_stop":
		if name != "docker_start" && a["duringDeployment"] != true {
			if found.State.Health.Status == "starting" {
				return "", fmt.Errorf("health is starting since %s. Check docker_logs and docker_inspect for a migration before trying again", found.State.StartedAt)
			}
			if project := found.Config.Labels["com.docker.compose.project"]; project != "" {
				filters, _ := json.Marshal(map[string][]string{"label": {"com.docker.compose.project=" + project}})
				data, err := h.engineJSON(ctx, "/containers/json?all=1&filters="+url.QueryEscape(string(filters)))
				if err != nil {
					return "", fmt.Errorf("couldn't check the Compose deployment: %w", err)
				}
				var members []struct{ Created int64 }
				if json.Unmarshal(data, &members) != nil || len(members) == 0 {
					return "", errors.New("couldn't check the Compose project's containers")
				}
				for _, member := range members {
					created := time.Unix(member.Created, 0)
					if created.After(now.Add(-2 * time.Minute)) {
						return "", fmt.Errorf("a Compose project container was created at %s. A deployment may be in progress. Check docker_list and deployment logs before trying again", created.UTC().Format(time.RFC3339))
					}
				}
			}
		}
		action := strings.TrimPrefix(name, "docker_")
		resp, err := h.engine(ctx, http.MethodPost, endpoint+action)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotModified {
			return fmt.Sprintf("Nothing to %s: the container was already in that state", action), nil
		}
		return fmt.Sprintf("Docker Engine returned HTTP %d", resp.StatusCode), nil
	}
	return "", errors.New("unknown Docker tool")
}

// engine sends one request to the Docker Engine, which is reachable only through its
// socket. RoundTrip never follows redirects. The caller closes the body.
func (h host) engine(ctx context.Context, method, endpoint string) (*http.Response, error) {
	return h.engineRequest(ctx, method, endpoint, nil)
}
func (h host) engineRequest(ctx context.Context, method, endpoint string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+endpoint, body) //nolint:gosec // The transport dials only the configured Unix socket.
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", h.socket)
	}}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return nil, requestFailure(req, "the Docker Engine", "docker_inspect", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		var problem struct {
			Message string `json:"message"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		_ = json.Unmarshal(data, &problem)
		return nil, fmt.Errorf("the Docker Engine returned HTTP %d: %s%s", resp.StatusCode, cmp.Or(problem.Message, "no reason given"), checkOutcome(method, resp.StatusCode, "docker_inspect"))
	}
	return resp, nil
}

func (h host) engineJSON(ctx context.Context, endpoint string) ([]byte, error) {
	resp, err := h.engine(ctx, http.MethodGet, endpoint)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const maxJSON = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
	if err != nil && ctx.Err() != nil {
		return nil, cutShort(ctx)
	}
	if err != nil || len(data) > maxJSON || !json.Valid(data) {
		return nil, errors.New("invalid or oversized Docker response")
	}
	return data, nil
}

// containers lists the visible ones. Each keeps its name and its read-only mark. Everything else
// shares the rest of the output, so a long list says less about each container and drops none
// unless the names alone are too long.
func (c config) containers(data []byte) (string, error) {
	var list []struct {
		Names         []string
		Image, Status string
		Created       int64
		Labels        map[string]json.RawMessage
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return "", err
	}
	type line struct {
		name, mark     string
		state, details []string
	}
	var lines []line
	spare := runnerproto.MaxOutput
	for _, v := range list {
		var details []string
		if v.Created != 0 {
			details = append(details, "created="+time.Unix(v.Created, 0).UTC().Format(time.RFC3339))
		}
		for _, field := range deploymentLabels {
			limit := 32
			if field.name == "deployedRevision" || field.name == "imageRevision" {
				limit = 40
			}
			if value := field.value(v.Labels, limit); value != "" {
				details = append(details, field.name+"="+value)
			}
		}
		for _, alias := range v.Names {
			n := strings.TrimPrefix(alias, "/")
			if !c.inspectable(n) {
				continue
			}
			l := line{name: n, state: []string{v.Image, v.Status}, details: details}
			if matches(c.ReadOnly.Containers, n) {
				l.mark = "\tread-only"
			}
			lines = append(lines, l)
			spare -= len(l.name) + len(l.mark) + len("\n")
		}
	}
	const namesOnly = "... Only the names fit.\n"
	more, note := "\t...", ""
	if dots := len(more) * len(lines); dots <= spare {
		spare -= dots
	} else {
		if more = ""; len(namesOnly) <= spare {
			note = namesOnly
		}
		spare = 0
	}
	var b strings.Builder
	for i, l := range lines {
		share := max(spare, 0) / (len(lines) - i)
		spare -= share
		end := "\n"
		add := func(parts []string) {
			for _, s := range parts {
				if len(s) >= share {
					end = more + "\n"
					continue
				}
				b.WriteString("\t" + s)
				share -= len(s) + 1
			}
		}
		b.WriteString(l.name)
		add(l.state)
		b.WriteString(l.mark)
		add(l.details)
		b.WriteString(end)
		spare += share
	}
	return b.String() + note, nil
}

func inspect(data []byte, readOnly bool) (string, error) {
	var v struct {
		Name       string
		Networks   []string
		ID         string `json:"Id,omitempty"`
		Image      string `json:",omitempty"`
		Created    string
		ReadOnly   bool              `json:",omitempty"`
		Deployment map[string]string `json:",omitempty"`
		State      struct {
			Status                string
			Running, OOMKilled    bool
			ExitCode              int
			StartedAt, FinishedAt string
		}
		RestartCount int
		Config       struct {
			Labels map[string]json.RawMessage `json:",omitempty"`
			User   string                     `json:",omitempty"`
			Image  string
			Env    []string
		}
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return "", err
	}
	var network struct {
		NetworkSettings struct{ Networks map[string]json.RawMessage }
	}
	if err := json.Unmarshal(data, &network); err != nil {
		return "", err
	}
	v.Networks = slices.Sorted(maps.Keys(network.NetworkSettings.Networks))
	v.Created = boundedValue(v.Created, 64)
	v.ReadOnly = readOnly
	v.Deployment = map[string]string{}
	for _, field := range deploymentLabels {
		if value := field.value(v.Config.Labels, 128); value != "" {
			v.Deployment[field.name] = value
		}
	}
	v.Config.Labels = nil
	for i, value := range v.Config.Env {
		v.Config.Env[i], _, _ = strings.Cut(value, "=")
	}
	v.Name = strings.TrimPrefix(v.Name, "/")
	out, err := json.Marshal(v)
	return string(out), err
}

// dockerLogs reads a container's log. A container with a terminal sends plain bytes.
// Any other sends frames, each with a header for the stream it belongs to. Only the
// container's configuration says which, because a terminal can print a frame header too.
func dockerLogs(r io.Reader, tty bool, grep string) (string, error) {
	out := capture{grep: grep}
	if tty {
		_, err := io.Copy(&out, r)
		return out.String(), err
	}
	var header [8]byte
	for {
		if _, err := io.ReadFull(r, header[:]); errors.Is(err, io.EOF) {
			return out.String(), nil
		} else if err != nil {
			return out.String(), fmt.Errorf("the Docker log broke off: %w", err)
		}
		if header[0] > 2 || !bytes.Equal(header[1:4], []byte{0, 0, 0}) {
			return out.String(), errors.New("the Docker log has an invalid frame")
		}
		if _, err := io.CopyN(&out, r, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			return out.String(), fmt.Errorf("the Docker log broke off: %w", err)
		}
	}
}

func (c config) inspectable(n string) bool { return c.visible(n) || matches(c.Commands.Containers, n) }
func (c config) visible(name string) bool {
	return matches(c.Containers, name) || matches(c.ReadOnly.Containers, name)
}

type deploymentLabel struct{ key, name string }

var deploymentLabels = []deploymentLabel{
	{"com.docker.compose.project", "project"},
	{"com.docker.compose.service", "service"},
	{"cd.doco.deployment.name", "deployment"},
	{"cd.doco.deployment.target.ref", "ref"},
	{"cd.doco.deployment.target.sha", "deployedRevision"},
	{"cd.doco.deployment.timestamp", "deployedAt"},
	{"cd.doco.deployment.trigger", "trigger"},
	{"cd.doco.source.name", "source"},
	{"org.opencontainers.image.version", "imageVersion"},
	{"org.opencontainers.image.revision", "imageRevision"},
	{"org.opencontainers.image.source", "imageSource"},
}

func (field deploymentLabel) value(labels map[string]json.RawMessage, limit int) string {
	var value string
	if raw := labels[field.key]; raw == nil || json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return boundedValue(value, limit)
}

func boundedValue(value string, limit int) string {
	value = strings.Join(strings.Fields(redact.Secrets(value)), " ")
	if len(value) > limit {
		return strings.ToValidUTF8(value[:limit-3], "") + "..."
	}
	return value
}
