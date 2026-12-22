package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

const (
	signedInFor  = 5 * time.Minute // how long to believe a good answer
	signedOutFor = 2 * time.Second // and a bad one, so someone who just signed in isn't told they didn't
	askTimeout   = 20 * time.Second
)

// statusCache remembers what asking the tool costs a process to find out.
type statusCache struct {
	mu        sync.Mutex
	binary    string // path and modification time the version belongs to
	version   string
	key       string // the API key the sign-in belongs to
	signIn    string // "api_key", "account" or ""
	checkedAt time.Time

	refusal engines.Refusal
}

func (e *Engine) Status(ctx context.Context) core.EngineStatus {
	st := core.EngineStatus{
		Name: name, Title: title, Models: []string{"sonnet", "opus", "haiku", "fable"},
		LoginCommandHint: "docker exec -it <container> firstline claude login",
	}
	st.Installing, st.InstallLog = e.install.snapshot()
	p := e.paths()
	bin, ok := p.find()
	if !ok {
		if e.c.Bin != "" {
			st.Problem = "There's no program at " + e.c.Bin + "."
		}
		return st
	}
	st.Installed = true
	key, err := e.c.Secrets.Secret(ctx, core.SecretAnthropicAPIKey)
	if err != nil {
		e.c.Log.Error("can't read the Anthropic API key", "error", err)
		st.Problem = "The stored API key can't be read."
		return st
	}

	c := &e.status
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := e.refresh(ctx, p, bin, key); err != nil {
		e.c.Log.Warn("can't ask Claude Code for its status", "error", err)
		st.Problem = "Claude Code is installed but doesn't answer."
		return st
	}
	st.Version, st.SignedIn, st.SignInMethod = c.version, c.signIn != "", c.signIn
	st.Problem = c.refusal.Problem(e.clock.Now())
	return st
}

// refresh asks the tool again when the last answer is too old. It needs the cache's lock.
func (e *Engine) refresh(ctx context.Context, p paths, bin, key string) error {
	c, now := &e.status, e.clock.Now()
	if key != c.key {
		c.key, c.checkedAt = key, time.Time{}
		c.refusal.Forget()
	}
	info, err := os.Stat(bin)
	if err != nil {
		return err
	}
	if binary := bin + info.ModTime().String(); binary != c.binary {
		out, err := ask(ctx, p, bin, key, "--version")
		if err != nil {
			return err
		}
		c.version, _, _ = strings.Cut(strings.TrimSpace(string(out)), " ")
		c.binary, c.checkedAt = binary, time.Time{}
	}
	believe := signedOutFor
	if c.signIn != "" {
		believe = signedInFor
	}
	if !c.checkedAt.IsZero() && now.Sub(c.checkedAt) < believe {
		return nil
	}
	out, err := ask(ctx, p, bin, key, "auth", "status", "--json")
	var status struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	// It exits with 1 when nobody is signed in, and still prints the answer.
	if jsonErr := json.Unmarshal(out, &status); jsonErr != nil {
		return errors.Join(err, jsonErr)
	}
	c.signIn, c.checkedAt = "", now
	if status.LoggedIn {
		c.signIn = "account"
		if status.AuthMethod == "api_key" {
			c.signIn = "api_key"
		}
	}
	return nil
}

func ask(ctx context.Context, p paths, bin, key string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // the operator's or the installed Claude Code
	cmd.Env = p.env(keyEnv(key)...)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func keyEnv(key string) []string {
	if key == "" {
		return nil
	}
	return []string{"ANTHROPIC_API_KEY=" + key}
}

// plan reports whether the tool is signed in to a Claude account, whose limits last for
// hours, rather than using an API key. key is the one we gave it. Without one it has to be an
// account, unless the tool said that it has a key of its own.
func (e *Engine) plan(key string) bool {
	e.status.mu.Lock()
	defer e.status.mu.Unlock()
	return e.status.signIn == "account" || e.status.signIn == "" && key == ""
}
