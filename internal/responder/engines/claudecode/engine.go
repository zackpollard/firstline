// Package claudecode drives the responder through the Claude Code command line
// tool. The tool is Anthropic's own, installed with their installer and unmodified,
// and signs in by itself; Firstline never reads its credentials.
package claudecode

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/responder/engines/internal/models"
)

const (
	name  = "claude-code"
	title = "Claude Code"

	installerURL = "https://claude.ai/install.sh"
)

type Config struct {
	// Bin is the operator's own Claude Code. Empty uses the one installed in DataDir.
	Bin     string
	Version string // what Install installs
	DataDir string
	Secrets core.Secrets
	Log     *slog.Logger
}

type Engine struct {
	c         Config
	clock     clock.Clock
	installer string
	// quiet is how long the tool may print nothing before it counts as hung, and
	// quietInTool the same while it waits for one of our tools.
	quiet, quietInTool time.Duration

	status  statusCache
	install installState
}

var (
	_ engines.Engine    = (*Engine)(nil)
	_ engines.Installer = (*Engine)(nil)
	_ engines.Searcher  = (*Engine)(nil)
)

func New(c Config) *Engine {
	if abs, err := filepath.Abs(c.DataDir); err == nil {
		c.DataDir = abs
	}
	return &Engine{c: c, clock: clock.System, installer: installerURL, quiet: 5 * time.Minute, quietInTool: 20 * time.Minute}
}

func Definition() engines.Definition {
	return engines.Definition{
		Info: integration.Info{
			Kind: name, Name: title, Description: "Anthropic's own program, run inside Firstline. Works with an API key or a Claude account.", Docs: "docs/design.md#ai-responder",
			Capabilities: []integration.Capability{{Name: "install"}, {Name: "search"}},
			Display: integration.Display{
				Install: &integration.Install{
					Before: "Firstline runs Anthropic's own installer and keeps the program with its data. By installing it you accept [Anthropic's terms](https://www.anthropic.com/legal/commercial-terms).",
					After:  "installed, exactly as Anthropic publishes it",
				},
				SignIn: &integration.SignIn{
					Help: "Use an API key, which suits a responder that works day and night, or your own Claude account, whose limits are meant for one person.",
					Key:  models.Key,
					Account: &integration.Account{
						Name:   "a Claude account",
						Before: "On the machine Firstline runs on, run this with the name of its container. It starts Claude Code's own sign-in.",
						After:  "Open the address it prints, sign in, and paste back the code. Firstline never sees your password or the account's tokens.",
					},
				},
			},
		},
		New: func(s engines.Setup) engines.Engine {
			return New(Config{Bin: s.Program, Version: s.Version, DataDir: s.DataDir, Secrets: s.Secrets, Log: s.Log})
		},
	}
}

// paths says where the tool and its files are.
type paths struct {
	bin    string
	home   string // "" leaves the operator's own HOME alone
	config string
	runs   string
}

func locate(bin, dataDir string) paths {
	root := filepath.Join(dataDir, "claude")
	p := paths{bin: bin, runs: filepath.Join(root, "runs")}
	if bin == "" {
		p.bin, p.home, p.config = filepath.Join(root, ".local", "bin", "claude"), root, filepath.Join(root, ".claude")
		return p
	}
	if p.config = os.Getenv("CLAUDE_CONFIG_DIR"); p.config == "" {
		p.config = filepath.Join(os.Getenv("HOME"), ".claude")
	}
	return p
}

func (e *Engine) paths() paths { return locate(e.c.Bin, e.c.DataDir) }

// find returns the tool's full path, or false when it isn't installed.
func (p paths) find() (string, bool) {
	path, err := exec.LookPath(p.bin)
	return path, err == nil
}

// The tool gets only what it needs from our environment, which holds secrets.
var passedOn = []string{
	"PATH", "LANG", "LC_ALL", "TZ", "TMPDIR",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
}

func (p paths) env(extra ...string) []string {
	keep := passedOn
	if p.home == "" {
		keep = append([]string{"HOME", "USER", "CLAUDE_CONFIG_DIR"}, passedOn...)
	}
	var env []string
	for _, name := range keep {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	if p.home != "" {
		// The version is pinned, so it mustn't replace itself.
		env = append(env, "HOME="+p.home, "CLAUDE_CONFIG_DIR="+p.config, "DISABLE_AUTOUPDATER=1")
	}
	return append(env, extra...)
}

// tail keeps the end of what's written to it.
type tail struct {
	mu   sync.Mutex
	max  int
	text []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = append(t.text, p...)
	if extra := len(t.text) - t.max; extra > 0 {
		t.text = append([]byte(nil), t.text[extra:]...)
	}
	return len(p), nil
}

func (t *tail) say(format string, args ...any) { _, _ = t.Write(fmt.Appendf(nil, format, args...)) }

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.text)
}
