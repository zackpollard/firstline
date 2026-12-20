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
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

var dockerID = regexp.MustCompile(`^[a-f0-9]{1,64}$`)

func (h host) docker(ctx context.Context, c config, name string, a runnerproto.Arguments, now time.Time) (string, error) {
	if name == "docker_list" {
		data, err := h.engineJSON(ctx, "/containers/json?all=1")
		if err != nil {
			return "", err
		}
		return c.containers(data)
	}
	wanted := a.String("container")
	allowed := matches(c.Containers, wanted)
	if !allowed && !dockerID.MatchString(wanted) {
		return "", denied("containers", c.Containers)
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
		Name   string
		Config struct{ Tty bool }
	}
	if err := json.Unmarshal(data, &found); err != nil {
		return "", errors.New("the Docker Engine described the container in an unknown format")
	}
	// When no container has the name, the Engine tries it as the start of an ID, and
	// could answer with one that isn't listed here.
	actual := strings.TrimPrefix(found.Name, "/")
	if found.ID == "" || actual == "" || !matches(c.Containers, actual) {
		return "", denied("containers", c.Containers)
	}
	if actual != wanted {
		return "", fmt.Errorf("use the container name %q instead of its ID", actual)
	}
	endpoint := "/containers/" + url.PathEscape(found.ID) + "/"
	switch name {
	case "docker_inspect":
		return inspect(data)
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
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+endpoint, nil)
	if err != nil {
		return nil, err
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

func (c config) containers(data []byte) (string, error) {
	var list []struct {
		Names         []string
		Image, Status string
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, v := range list {
		for _, alias := range v.Names {
			n := strings.TrimPrefix(alias, "/")
			if matches(c.Containers, n) {
				fmt.Fprintf(&b, "%s\t%s\t%s\n", n, v.Image, v.Status)
			}
		}
	}
	return b.String(), nil
}

func inspect(data []byte) (string, error) {
	var v struct {
		Name  string
		State struct {
			Status                string
			Running, OOMKilled    bool
			ExitCode              int
			StartedAt, FinishedAt string
		}
		RestartCount int
		Config       struct {
			Image string
			Env   []string
		}
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return "", err
	}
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
