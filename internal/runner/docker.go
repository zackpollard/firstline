package runner

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

func (h host) docker(ctx context.Context, c config, name string, a runnerproto.Arguments, now time.Time) (string, error) {
	container := a.String("container")
	if name != "docker_list" && !matches(c.Containers, container) {
		return "", errDenied
	}
	method := http.MethodGet
	endpoint := "/containers/" + url.PathEscape(container) + "/"
	switch name {
	case "docker_list":
		endpoint = "/containers/json?all=1"
	case "docker_inspect":
		endpoint += "json"
	case "docker_stats":
		endpoint += "stats?stream=false&one-shot=true"
	case "docker_logs":
		q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "follow": {"0"}, "tail": {strconv.Itoa(a.Int("tail", 100))}}
		if s := a.String("since"); s != "" {
			at, err := since(s, now)
			if err != nil {
				return "", err
			}
			q.Set("since", at)
		}
		endpoint += "logs?" + q.Encode()
	case "docker_restart", "docker_start", "docker_stop":
		method = http.MethodPost
		endpoint += strings.TrimPrefix(name, "docker_")
	default:
		return "", errDenied
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+endpoint, nil)
	if err != nil {
		return "", err
	}
	// RoundTrip never follows redirects. The Engine is reachable only via this socket.
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", h.socket)
	}}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return "", errors.New("cannot reach the Docker Engine")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("the Docker Engine returned HTTP %d", resp.StatusCode)
	}
	if method == http.MethodPost {
		return fmt.Sprintf("Docker Engine returned HTTP %d", resp.StatusCode), nil
	}
	if name == "docker_logs" {
		return dockerLogs(resp.Body, a.String("grep"))
	}
	const maxJSON = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
	if err != nil || len(data) > maxJSON || !json.Valid(data) {
		return "", errors.New("invalid or oversized Docker response")
	}
	switch name {
	case "docker_inspect":
		return inspect(data)
	case "docker_list":
		return c.containers(data)
	default:
		return string(data), nil
	}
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
	out, err := json.Marshal(v)
	return string(out), err
}

func dockerLogs(r io.Reader, grep string) (string, error) {
	out := capture{grep: grep}
	first := true
	var header [8]byte
	for {
		n, err := io.ReadFull(r, header[:])
		if errors.Is(err, io.EOF) {
			return out.String(), nil
		}
		// TTY containers send plain bytes instead of multiplexed frames.
		if first && n > 0 && (header[0] > 2 || n >= 4 && !bytes.Equal(header[1:4], []byte{0, 0, 0})) {
			_, _ = out.Write(header[:n])
			_, err = io.Copy(&out, r)
			return out.String(), err
		}
		first = false
		if err != nil || header[0] > 2 || !bytes.Equal(header[1:4], []byte{0, 0, 0}) {
			return "", errors.New("invalid Docker log frame")
		}
		if _, err := io.CopyN(&out, r, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			return "", errors.New("incomplete Docker log frame")
		}
	}
}
