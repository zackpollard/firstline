package runner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

type commandSession struct{}
type secureSession struct{}

// askSession marks a core that asks a person about what the file doesn't list.
type askSession struct{}

// These are complete messages for the incident, before any script output.
type commandFailure string

func (e commandFailure) Error() string { return string(e) }

// notStarted says why a command never began, so that nobody takes it for one that didn't help.
func notStarted(ctx context.Context, err error) error {
	var said commandFailure
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return commandFailure(runnerproto.NotRun("its time was up before it could start"))
	case ctx.Err() != nil:
		return commandFailure(runnerproto.NotRun(whyStopped(ctx)))
	case errors.As(err, &said):
		return commandFailure(runnerproto.DidNotRun + ". " + string(said))
	}
	return commandFailure(runnerproto.NotRun(err.Error()))
}

var errStopped = errors.New("stopped by the server")

// whyStopped says why a command's context ended, in words that follow "because". A command belongs
// to the session it came with, and other calls end only with their time or the runner.
func whyStopped(ctx context.Context) string {
	switch cause := context.Cause(ctx); {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "its time was up"
	case errors.Is(cause, errStopped):
		return "Firstline stopped it"
	case errors.Is(cause, errConfigChanged):
		return "the runner's settings changed"
	case errors.Is(cause, context.Canceled):
		return "the runner was shut down"
	default:
		return "the connection to Firstline was lost"
	}
}

func killed(why string) error {
	return commandFailure("Killed the command, because " + why + ". What it did before that stays, so check before repeating it.")
}

func checkSession(ctx context.Context, c config, call runnerproto.Call) error {
	nonce, _ := ctx.Value(commandSession{}).(string)
	if nonce == "" || call.Revision != id.Hash(nonce+c.revision) || call.Reason == "" {
		return errors.New("it has no matching approval for this runner session")
	}
	return nil
}

// prepare checks an approved command once more on this host and returns what starts it. While it
// returns an error, nothing has happened.
func (h host) prepare(ctx context.Context, c config, call runnerproto.Call, a runnerproto.Arguments) (start func() (string, error), err error) {
	if err := checkSession(ctx, c, call); err != nil {
		return nil, err
	}
	if call.Tool == "run_command" {
		refs, err := runnerproto.Bindings(a.String("secrets"))
		if err != nil || len(refs) != len(call.Values) {
			return nil, errors.New("the secret values do not match the command")
		}
		if len(refs) > 0 && ctx.Value(secureSession{}) != true {
			return nil, commandFailure(runnerproto.SecretTransport)
		}
		for env := range refs {
			if !runnerproto.ValidValue(call.Values[env]) {
				return nil, errors.New("a secret is missing or invalid")
			}
		}
		if a.String("container") == "" {
			if !on(c.Commands.Host) || a.String("uid") != strconv.Itoa(os.Geteuid()) {
				return nil, errors.New("the runner user changed")
			}
			return func() (string, error) { return runApproved(ctx, a, call.Values) }, nil
		}
	}
	found, _, err := h.container(ctx, c, call.Tool, a.String("container"))
	if err != nil {
		return nil, err
	}
	if ownContainer(found.ID) {
		return nil, errDenied
	}
	if found.ID != a.String("containerId") || found.Image != a.String("image") {
		return nil, errors.New("the container or image changed since approval")
	}
	if call.Tool == "run_command" {
		if cmp.Or(found.Config.User, "root") != a.String("user") {
			return nil, errors.New("the container user changed since approval")
		}
		return func() (string, error) { return h.execScript(ctx, found.endpoint(), a, call.Values) }, nil
	}
	network := a.String("network")
	if !slices.Contains(c.Commands.Networks, network) {
		return nil, denied("commands.networks", c.Commands.Networks)
	}
	data, err := h.engineJSON(ctx, "/networks/"+url.PathEscape(network))
	if err != nil {
		return nil, err
	}
	var target struct{ ID, Name string }
	if json.Unmarshal(data, &target) != nil || target.Name != network || len(target.ID) != 64 || !dockerID.MatchString(target.ID) {
		return nil, errors.New("the Docker Engine did not return the named network")
	}
	return func() (string, error) { return h.join(ctx, found, target.ID, network) }, nil
}

// namesOn is what others on a network call a container of Docker Compose. Compose gives them on
// connecting, and Docker by itself only the container's name.
func (found container) namesOn(network string) []string {
	service := found.Config.Labels["com.docker.compose.service"]
	// Docker refuses names on its own default network.
	if service == "" || network == "bridge" {
		return nil
	}
	names := []string{strings.TrimPrefix(found.Name, "/")}
	// "docker compose run" doesn't pass its container off as the service.
	if !strings.EqualFold(found.Config.Labels["com.docker.compose.oneoff"], "true") {
		names = append(names, service)
	}
	for _, known := range found.NetworkSettings.Networks[network].Aliases {
		if !slices.Contains(names, known) {
			names = append(names, known)
		}
	}
	return names
}

// joined says what a connection has, and what may be missing.
func (found container) joined(network string, names []string) string {
	text := "Connected " + strings.TrimPrefix(found.Name, "/") + " to " + network
	if len(names) > 0 {
		text += ", where others find it as " + strings.Join(names, " or ")
	}
	before, known := found.NetworkSettings.Networks[network]
	var fixed []string
	for _, address := range []string{before.IPAMConfig.IPv4Address, before.IPAMConfig.IPv6Address} {
		if address != "" {
			fixed = append(fixed, address)
		}
	}
	switch {
	case len(fixed) > 0:
		text += ". It had asked for the fixed address " + strings.Join(fixed, " and ") + " there, which isn't set now. What relies on that may still fail until the container is created again"
	case len(names) > 0 && !known:
		text += ". If its Compose file gives it another name or a fixed address there, that's missing until the container is created again"
	}
	return text
}

// join connects a container to a network. Only a clear no from Docker means that nothing happened.
func (h host) join(ctx context.Context, found container, networkID, network string) (string, error) {
	type endpoint struct{ Aliases []string }
	request := struct {
		Container      string
		EndpointConfig *endpoint `json:",omitempty"`
	}{Container: found.ID}
	names := found.namesOn(network)
	if len(names) > 0 {
		request.EndpointConfig = &endpoint{names}
	}
	body, _ := json.Marshal(request)
	resp, err := h.engineRequest(ctx, http.MethodPost, "/networks/"+networkID+"/connect", bytes.NewReader(body))
	refusal, answered := errors.AsType[engineError](err)
	dial, unsent := errors.AsType[*net.OpError](err)
	why := errNoDocker.Error()
	switch {
	case err == nil:
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return found.joined(network, names), nil
		}
		why = "the Docker Engine did not confirm the connection"
	case answered:
		refusal.advice = ""
		if why = refusal.Error(); refusal.status < 500 {
			return "", notStarted(context.WithoutCancel(ctx), refusal)
		}
	case unsent && dial.Op == "dial":
		return "", notStarted(ctx, errNoDocker)
	case ctx.Err() != nil:
		why = whyStopped(ctx) + " before the Docker Engine answered"
	}
	return "", commandFailure(runnerproto.OutcomeUnknown + ", because " + why + ". Check with docker_inspect before repeating it.")
}

func runApproved(ctx context.Context, a runnerproto.Arguments, values map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(a.Int("seconds", 0))*time.Second)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "--", a.String("command")) //nolint:gosec // Explicit host opt-in and one signed approval per script.
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	for k, v := range values {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	kill := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = kill
	cmd.WaitDelay = stopDelay
	buf := capture{private: len(values) > 0}
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		return "", notStarted(ctx, err)
	}
	err := cmd.Wait()
	_ = kill()
	out := fmt.Sprintf("Exit code %d after %s\n"+groupNotice+"\n%s", cmd.ProcessState.ExitCode(), time.Since(start).Round(time.Millisecond), buf.String())
	if ctx.Err() != nil {
		return out, killed(whyStopped(ctx))
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return out, err
}
