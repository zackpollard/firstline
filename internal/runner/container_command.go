package runner

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

func ownContainer(id string) bool {
	name, _ := os.Hostname()
	if len(name) >= 12 && strings.HasPrefix(id, name) {
		return true
	}
	mounts, _ := os.ReadFile("/proc/self/mountinfo")
	return bytes.Contains(mounts, []byte("/containers/"+id+"/"))
}

var errNoDocker = errors.New("the runner got no answer from the Docker Engine")

func (h host) createExec(ctx context.Context, endpoint string, argv []string, values map[string]string) (string, error) {
	var env []string
	for k, v := range values {
		env = append(env, k+"="+v)
	}
	body, _ := json.Marshal(map[string]any{"Env": env, "Cmd": argv, "AttachStdout": true, "AttachStderr": true, "Tty": false, "Privileged": false})
	resp, err := h.engineRequest(ctx, http.MethodPost, endpoint+"exec", bytes.NewReader(body))
	// Creating one starts nothing yet, whatever became of the request.
	if refusal, ok := errors.AsType[engineError](err); ok {
		refusal.advice = ""
		return "", refusal
	}
	if err != nil {
		return "", errNoDocker
	}
	defer resp.Body.Close()
	var reply struct{ ID string }
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&reply) != nil || len(reply.ID) != 64 || !dockerID.MatchString(reply.ID) {
		return "", errors.New("missing Docker exec ID")
	}
	return reply.ID, nil
}

func (h host) startExec(ctx context.Context, id string) (io.ReadCloser, error) {
	resp, err := h.engineRequest(ctx, http.MethodPost, "/exec/"+id+"/start", strings.NewReader(`{"Detach":false,"Tty":false}`))
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (h host) execExit(ctx context.Context, id string) (int, bool) {
	data, err := h.engineJSON(ctx, "/exec/"+id+"/json")
	var v struct {
		Running  *bool
		ExitCode *int
	}
	if err != nil || json.Unmarshal(data, &v) != nil || v.Running == nil || *v.Running || v.ExitCode == nil {
		return 0, false
	}
	return *v.ExitCode, true
}

// The wrapper writes its PID to stdout before replacing itself with the script.
// Docker can split that line between frames or include script output in the same frame.
func execOutput(r io.Reader, out *capture) (int, error) {
	var header [8]byte
	var line strings.Builder
	pid := 0
	startupError := false
	for {
		_, err := io.ReadFull(r, header[:])
		if errors.Is(err, io.EOF) {
			return pid, nil
		}
		if err != nil {
			return pid, err
		}
		if header[0] != 1 && header[0] != 2 {
			return pid, errors.New("unexpected Docker stream")
		}
		n := int64(binary.BigEndian.Uint32(header[4:]))
		for header[0] == 1 && pid == 0 && !startupError && n > 0 {
			var b [1]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return pid, err
			}
			n--
			if b[0] == '\n' {
				p, err := strconv.Atoi(line.String())
				if err != nil || p <= 1 {
					return 0, errors.New("invalid process ID")
				}
				pid = p
			} else if b[0] < '0' || b[0] > '9' || line.Len() >= 9 {
				startupError = true
				_, _ = out.Write([]byte(line.String()))
				_, _ = out.Write(b[:])
			} else {
				line.WriteByte(b[0])
			}
		}
		if _, err := io.CopyN(out, r, n); err != nil {
			return pid, err
		}
	}
}

// stopLimit is how long stopping a script in a container may take. Creating and starting the
// kill are requests of their own, which a busy Docker can take seconds to answer.
const stopLimit = 10 * time.Second

const (
	groupNotice = "Processes that started a new session or process group may still be running."
	// Only a script on the host has its group killed after it ended by itself.
	leftNotice = "Anything the script left in the background may still be running."
)

// stopExec kills a script in a container and says what became of it. why follows "because".
func (h host) stopExec(endpoint, id string, pid int, why string) error {
	ctx, cancel := context.WithTimeout(context.Background(), stopLimit)
	defer cancel()
	uncertain := commandFailure(runnerproto.MayStillRun + ". The runner tried to stop it, because " + why + ". Docker exec ID: " + id + ". " + groupNotice)
	if pid <= 1 {
		return uncertain
	}
	// The shell has a kill of its own, and many images have no other. Not every shell takes a -- there.
	kill, err := h.createExec(ctx, endpoint, []string{"/bin/sh", "-c", `kill -KILL "-$1"`, "sh", strconv.Itoa(pid)}, nil)
	if err != nil {
		return uncertain
	}
	body, err := h.startExec(ctx, kill)
	if err != nil {
		return uncertain
	}
	_, _ = io.Copy(io.Discard, body)
	_ = body.Close()
	// BusyBox can report a command-line error even when it killed the group.
	// Inspect the original exec, not the helper.
	for ctx.Err() == nil {
		if code, done := h.execExit(ctx, id); done {
			if code == 137 {
				return commandFailure(killed(why).Error() + " " + groupNotice)
			}
			return commandFailure(unknownExec(id) + " " + groupNotice)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return uncertain
}

func unknownExec(id string) string {
	return runnerproto.OutcomeUnknown + ". Docker exec ID: " + id + "."
}

func (h host) execScript(ctx context.Context, endpoint string, a runnerproto.Arguments, values map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(a.Int("seconds", 0))*time.Second)
	defer cancel()
	start := time.Now()
	id, err := h.createExec(ctx, endpoint, []string{"/bin/sh", "-c", `echo $$; exec /bin/sh -c "$1"`, "sh", a.String("command")}, values)
	if err != nil {
		return "", notStarted(ctx, err)
	}
	why := func() string {
		if ctx.Err() != nil {
			return whyStopped(ctx)
		}
		return "the connection to Docker broke off"
	}
	body, err := h.startExec(ctx, id)
	if err != nil {
		return "", h.stopExec(endpoint, id, 0, why())
	}
	defer body.Close()
	buf := capture{private: len(values) > 0}
	pid, err := execOutput(body, &buf)
	out := buf.String()
	if pid == 0 && strings.Contains(out, "/bin/sh") && (strings.Contains(out, "no such file") || strings.Contains(out, "not found")) {
		return "", commandFailure(runnerproto.NoShell)
	}
	if err != nil || ctx.Err() != nil {
		return out, h.stopExec(endpoint, id, pid, why())
	}
	code, done := h.execExit(ctx, id)
	if ctx.Err() != nil {
		return out, h.stopExec(endpoint, id, pid, why())
	}
	if !done || pid == 0 {
		return out, commandFailure(unknownExec(id))
	}
	result := fmt.Sprintf("Exit code %d after %s\n%s\n%s", code, time.Since(start).Round(time.Millisecond), leftNotice, out)
	if code != 0 {
		return result, errors.New("command failed")
	}
	return result, nil
}
