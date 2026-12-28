// Package runnerproto defines the versioned protocol between a runner and the core.
package runnerproto

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

const (
	// DidNotRun starts what's said about a call that certainly had no effect.
	DidNotRun = "It didn't run"
	NoShell   = DidNotRun + ". This image has no shell."
	// NotAllowed starts what's said about a call that the host's own file refuses.
	NotAllowed = "that is not allowed on this host"
	// OutcomeUnknown and MayStillRun start what's said about a command that may have done
	// something, or may still be at it.
	OutcomeUnknown = "The outcome is unknown"
	MayStillRun    = "The command may still be running"
	// RequestTool sends one of Firstline's named requests from the runner's host. It isn't among
	// the Builtins, so neither a person nor the responder can call it by name.
	RequestTool = "http_request"
	MaxRequests = 100
	Version     = 1
	MaxArgs     = 64 << 10
	MaxOutput   = 48 << 10
	MaxScripts  = 128
	MaxFrame    = 320 << 10
	// MaxScriptDetails leaves room in a frame for everything else a runner says about itself.
	MaxScriptDetails = 256 << 10
)

// NotRun is the result of a call that somebody stopped before it had an effect.
func NotRun(why string) string { return DidNotRun + ", because " + why + "." }

// CommandRan reads from a command's error whether it ran. What Firstline says comes before what the
// script printed, so a script can't claim that it never started.
func CommandRan(output string) domain.ToolRan {
	switch {
	case strings.HasPrefix(output, DidNotRun):
		return domain.RanNo
	case strings.HasPrefix(output, OutcomeUnknown), strings.HasPrefix(output, MayStillRun):
		return domain.RanUnknown
	}
	return domain.RanYes
}

type Enrollment struct {
	Version   int    `json:"version"`
	Token     string `json:"token"`
	PublicKey []byte `json:"publicKey"`
	Name      string `json:"name,omitempty"`
}

type Identity struct {
	Version   int    `json:"version"`
	RunnerID  string `json:"runnerId"`
	PublicKey []byte `json:"publicKey"`
}

type Capabilities struct {
	CommandSecrets    bool                        `json:"commandSecrets,omitempty"`
	CommandContainers []string                    `json:"commandContainers,omitempty"`
	CommandNetworks   []string                    `json:"commandNetworks,omitempty"`
	CommandUID        string                      `json:"commandUid,omitempty"`
	CommandRevision   string                      `json:"commandRevision,omitempty"`
	OS                string                      `json:"os"`
	Arch              string                      `json:"arch"`
	Version           string                      `json:"version"`
	Tools             []string                    `json:"tools"`
	Scripts           map[string]domain.ToolClass `json:"scripts"`
	ScriptDetails     map[string]ScriptDetails    `json:"scriptDetails,omitempty"`
	ScriptTimeoutsMS  map[string]int64            `json:"scriptTimeoutsMs,omitempty"`
	// Requests are the addresses it sends requests to. It's missing from a runner that can't
	// send any, and empty from one that lists none.
	Requests []string `json:"requests,omitzero"`
	// Asks is what the file lists, from a runner that takes an approved call for anything else.
	Asks *domain.HostList `json:"asks,omitempty"`
}

type Message struct {
	Version   int           `json:"version"`
	Type      string        `json:"type"`
	Nonce     string        `json:"nonce,omitempty"`
	RunnerID  string        `json:"runnerId,omitempty"`
	Signature []byte        `json:"signature,omitempty"`
	Host      *Capabilities `json:"host,omitempty"`
	Call      *Call         `json:"call,omitempty"`
	Result    *Result       `json:"result,omitempty"`
	Ack       string        `json:"ack,omitempty"`
}

type Call struct {
	Values   map[string]string `json:"values,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	ID       string            `json:"id"`
	Tool     string            `json:"tool"`
	Revision string            `json:"revision,omitempty"`
	Class    domain.ToolClass  `json:"class"`
	// Base64 preserves the exact signed bytes, including whitespace and escapes.
	Args      []byte    `json:"args"`
	Deadline  time.Time `json:"deadline"`
	Signature []byte    `json:"signature"`
}

type Result struct {
	ID        string `json:"id"`
	Output    string `json:"output"`
	IsError   bool   `json:"isError"`
	Truncated bool   `json:"truncated"`
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,95}$`)

func ValidID(s string) bool { return identifier.MatchString(s) }

func Read(ctx context.Context, conn *websocket.Conn) (Message, error) {
	var m Message
	kind, b, err := conn.Read(ctx)
	if err != nil {
		return m, err
	}
	if kind != websocket.MessageText || !utf8.Valid(b) || !json.Valid(b) {
		return m, errors.New("invalid runner message")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || m.Version != Version {
		return m, errors.New("unsupported runner message")
	}
	return m, nil
}

func Write(ctx context.Context, conn *websocket.Conn, m Message) error {
	m.Version = Version
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, b)
}

// Encoding the fields as a string array keeps their boundaries unambiguous.
func fields(parts ...string) []byte {
	b, _ := json.Marshal(parts)
	return b
}

func Auth(nonce, runnerID string) []byte {
	return fields("firstline-runner-auth-v1", nonce, runnerID)
}

func (c Call) signed(runnerID string) []byte {
	digest := sha256.Sum256(c.Args)
	if len(c.Values) > 0 {
		raw, _ := json.Marshal(c.Values)
		values := sha256.Sum256(raw)
		return fields("firstline-command-v2", runnerID, c.ID, c.Tool, string(c.Class), c.Revision, c.Reason, hex.EncodeToString(digest[:]), hex.EncodeToString(values[:]), c.Deadline.UTC().Format(time.RFC3339Nano))
	}
	if domain.IsCommand(c.Tool) || c.Reason != "" {
		return fields("firstline-command-v1", runnerID, c.ID, c.Tool, string(c.Class), c.Revision, c.Reason, hex.EncodeToString(digest[:]), c.Deadline.UTC().Format(time.RFC3339Nano))
	}
	class := string(c.Class)
	if c.Revision != "" {
		class += ":" + c.Revision
	}

	return fields("firstline-runner-call-v1", runnerID, c.ID, c.Tool, class, hex.EncodeToString(digest[:]), c.Deadline.UTC().Format(time.RFC3339Nano))
}

func (c *Call) Sign(key ed25519.PrivateKey, runnerID string) {
	c.Signature = ed25519.Sign(key, c.signed(runnerID))
}

// Authentic reports whether the core with this key made the call for this runner.
func (c Call) Authentic(key ed25519.PublicKey, runnerID string) bool {
	return len(key) == ed25519.PublicKeySize && ValidID(c.ID) && ValidID(c.Tool) && len(c.Args) <= MaxArgs && utf8.Valid(c.Args) &&
		ed25519.Verify(key, c.signed(runnerID), c.Signature)
}

// Verify reports whether a call is authentic and its deadline is still ahead.
func (c Call) Verify(key ed25519.PublicKey, runnerID string, now time.Time) bool {
	return c.Deadline.After(now) && c.Authentic(key, runnerID)
}

func (r *Result) Sanitize() {
	s := redact.Secrets(strings.ToValidUTF8(strings.ReplaceAll(r.Output, "\x00", "�"), "�"))
	if len(s) <= MaxOutput {
		r.Output = s
		return
	}
	const note = "\n... output truncated ...\n"
	n := (MaxOutput - len(note)) / 2
	i, j := n, len(s)-n
	for !utf8.RuneStart(s[i]) {
		i--
	}
	for !utf8.RuneStart(s[j]) {
		j++
	}
	r.Output = s[:i] + note + s[j:]
	r.Truncated = true
}
