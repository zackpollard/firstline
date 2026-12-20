package runner

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

var namespaceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

type kubeClient struct {
	base, tokenFile string
	transport       *http.Transport
}

func inCluster(server, port, dir string) *kubeClient {
	if server == "" || port == "" {
		return nil
	}
	roots := x509.NewCertPool()
	ca, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return nil
	}
	token := filepath.Join(dir, "token")
	if data, err := os.ReadFile(token); err != nil || strings.TrimSpace(string(data)) == "" {
		return nil
	}
	return &kubeClient{
		base: "https://" + net.JoinHostPort(server, port), tokenFile: token,
		transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, IdleConnTimeout: time.Minute},
	}
}

func (k *kubeClient) request(ctx context.Context, method, path, body string) (*http.Response, error) {
	// Kubernetes rotates projected service account tokens while the pod is running.
	token, err := os.ReadFile(k.tokenFile)
	if err != nil || strings.TrimSpace(string(token)) == "" {
		return nil, errors.New("cannot read the Kubernetes service account token")
	}
	req, err := http.NewRequestWithContext(ctx, method, k.base+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	if method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	unsure := ""
	if method != http.MethodGet {
		unsure = ". It may have taken effect, so check before repeating it"
	}
	resp, err := k.transport.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, interrupted(ctx)
		}
		return nil, fmt.Errorf("no answer from the Kubernetes API: %w%s", err, unsure)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		if resp.StatusCode < 500 {
			unsure = "" // it was refused
		}
		return nil, fmt.Errorf("the Kubernetes API answered %s to %s %s%s", resp.Status, method, path, unsure)
	}
	return resp, nil
}

func (k *kubeClient) read(ctx context.Context, path string, dest any) error {
	resp, err := k.request(ctx, http.MethodGet, path, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit || json.Unmarshal(data, dest) != nil {
		return errors.New("invalid or oversized Kubernetes response")
	}
	return nil
}

func kubePath(kind, ns string) string {
	var prefix string
	switch kind {
	case "pods", "nodes", "events", "services":
		prefix = "/api/v1"
	case "deployments", "statefulsets", "daemonsets":
		prefix = "/apis/apps/v1"
	case "jobs":
		prefix = "/apis/batch/v1"
	case "ingresses":
		prefix = "/apis/networking.k8s.io/v1"
	default:
		return ""
	}
	if ns != "" {
		prefix += "/namespaces/" + ns
	}
	return prefix + "/" + kind
}

func (k *kubeClient) run(ctx context.Context, namespaces []string, tool string, a runnerproto.Arguments, now time.Time) (string, error) {
	ns, kind, name := a.String("namespace"), a.String("kind"), a.String("name")
	if pod := a.String("pod"); pod != "" {
		kind, name = "pods", pod
	}
	all := slices.Contains(namespaces, "*")
	if kind == "nodes" {
		if !all {
			return "", errors.New("nodes are cluster-wide and require * in namespaces")
		}
		if ns != "" {
			return "", errors.New("omit namespace for nodes")
		}
	} else if ns == "" && tool != "kube_get" {
		return "", errors.New("give the namespace of this object")
	} else if ns != "" && !all && !slices.Contains(namespaces, ns) {
		return "", denied("namespaces", namespaces)
	}
	if tool == "kube_get" {
		if ns != "" || all {
			namespaces = []string{ns}
		}
		return k.list(ctx, kind, namespaces)
	}
	path := kubePath(kind, ns) + "/" + name
	switch tool {
	case "kube_describe":
		return k.describe(ctx, kind, ns, path)
	case "kube_logs":
		return k.logs(ctx, path, a, now)
	case "kube_rollout_restart":
		patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`, now.UTC().Format(time.RFC3339Nano))
		return k.change(ctx, http.MethodPatch, path, patch, "Restart requested for "+kind+"/"+name+" in "+ns+".")
	case "kube_delete_pod":
		return k.change(ctx, http.MethodDelete, path, "", "Deletion requested for pod "+name+" in "+ns+".")
	}
	return "", errDenied
}

func (k *kubeClient) change(ctx context.Context, method, path, body, confirmation string) (string, error) {
	resp, err := k.request(ctx, method, path, body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	return confirmation, nil
}

func (k *kubeClient) logs(ctx context.Context, path string, a runnerproto.Arguments, now time.Time) (string, error) {
	q := url.Values{"tailLines": {strconv.Itoa(a.Int("tail", 100))}}
	if container := a.String("container"); container != "" {
		q.Set("container", container)
	}
	if a["previous"] == true {
		q.Set("previous", "true")
	}
	if s := a.String("since"); s != "" {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			d, err := time.ParseDuration(s)
			if err != nil || d <= 0 {
				return "", errors.New("since must be an RFC 3339 time or a positive duration like 10m")
			}
			at = now.Add(-d)
		}
		q.Set("sinceTime", at.UTC().Format(time.RFC3339))
	}
	resp, err := k.request(ctx, http.MethodGet, path+"/log?"+q.Encode(), "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	out := capture{grep: a.String("grep")}
	_, err = io.Copy(&out, resp.Body)
	return out.String(), err
}
