// Package file reads a plugin: one JSON file that anybody may have written. It checks everything
// that can be checked without this installation, and changes and fetches nothing.
//
// Its types are what authors write. Firstline keeps reading every file that it once took, so a
// name in here never changes, and a new limit can only be a wider one.
package file

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/domain"
)

// Format is the version of the file's form.
const Format = 1

const (
	// MaxSize is how large a file may be at all, MaxContent how large without code, and MaxCode how large the
	// code alone.
	MaxSize    = 2 << 20
	MaxContent = 256 << 10
	MaxCode    = 1 << 20
	maxDepth   = 32
)

type File struct {
	Format  int    `json:"format"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	By      string `json:"by,omitempty"`
	Home    string `json:"home,omitempty"`
	Needs   string `json:"needs,omitempty"`
	// Provides is what the code adds. Neither is there without the other.
	Provides []Provider `json:"provides,omitempty"`
	Content  Content    `json:"content,omitzero"`
	// Code is JavaScript. It comes last, so that people who open the file see the rest.
	Code string `json:"code,omitempty" lines:"many"`
}

// Content is what somebody can pick from. Picked items become ordinary requests, runbooks, check
// rules, tool servers and monitors.
type Content struct {
	Fields      []Field      `json:"fields,omitempty"`
	Requests    []Request    `json:"requests,omitempty"`
	Runbooks    []Runbook    `json:"runbooks,omitempty"`
	CheckRules  []CheckRule  `json:"checkRules,omitempty"`
	ToolServers []ToolServer `json:"toolServers,omitempty"`
	Monitors    []Monitor    `json:"monitors,omitempty"`
}

// Empty reports whether there's nothing to pick.
func (c Content) Empty() bool {
	return len(c.Requests)+len(c.Runbooks)+len(c.CheckRules)+len(c.ToolServers)+len(c.Monitors) == 0
}

const (
	FieldURL    = "url"
	FieldText   = "text"
	FieldSecret = "secret"
)

// Field is something that only the installer knows. ${name} stands for an address or a text, and
// {{secret.name}} for a secret, whose value never gets into an item.
type Field struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Type     string `json:"type" enum:"url,text,secret"`
	Required bool   `json:"required,omitempty"`
	Help     string `json:"help,omitempty"`
}

// Request has no ask and no runner: it always asks before it runs, and where it's sent from is
// for the installer to say.
type Request struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Method      string              `json:"method"`
	URL         string              `json:"url"`
	Headers     map[string]string   `json:"headers,omitempty"`
	Body        json.RawMessage     `json:"body,omitempty"`
	Args        map[string]Argument `json:"args,omitempty"`
	Answer      Answer              `json:"answer,omitzero"`
	Class       domain.ToolClass    `json:"class"`
}

type Argument struct {
	Description string   `json:"description"`
	Values      []string `json:"values,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
}

type Answer struct {
	Text   bool          `json:"text,omitempty"`
	Fields []AnswerField `json:"fields,omitempty"`
	Limit  int           `json:"limit,omitempty"`
}

type AnswerField struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Runbook has no components, because those are the installer's.
type Runbook struct {
	Slug   string   `json:"slug"`
	Title  string   `json:"title"`
	Checks []string `json:"checks,omitempty"`
	Body   string   `json:"body" lines:"many"`
}

// CheckRule has a name, so that an update finds it again. It can't mute anything.
type CheckRule struct {
	Name         string            `json:"name"`
	MatchName    string            `json:"matchName,omitempty"`
	MatchLabels  map[string]string `json:"matchLabels,omitempty"`
	Impact       *domain.Impact    `json:"impact,omitempty"`
	GraceSeconds *int64            `json:"graceSeconds,omitempty"`
}

// ToolServer says what its author thinks of its tools. The installer decides.
type ToolServer struct {
	Slug      string           `json:"slug"`
	Name      string           `json:"name"`
	URL       string           `json:"url"`
	Class     domain.ToolClass `json:"class,omitempty"`
	ReadTools []string         `json:"readTools,omitempty"`
}

// The oldest Firstline that reads a report at all, and one that knows what makes appreport.Rules newer.
const (
	MonitorsSince = "0.24"
	NewerSince    = "0.27"
)

// Since says which Firstline a monitor needs. An older one would misread newer rules and find no problems.
func (m Monitor) Since() string {
	if appreport.Rules(m.Read).Newer() {
		return NewerSince
	}
	return MonitorsSince
}

// MonitorsNeed says which Firstline all of the monitors need, or nothing if there are none.
func (c Content) MonitorsNeed() string {
	need := ""
	for _, m := range c.Monitors {
		if since := m.Since(); need == "" || Older(need+".0", since) {
			need = since
		}
	}
	return need
}

// Monitor names a request in the same file. Only the installer can turn it on.
type Monitor struct {
	Name            string             `json:"name"`
	Kind            domain.MonitorKind `json:"kind"`
	Request         string             `json:"request"`
	IntervalSeconds int64              `json:"intervalSeconds"`
	TimeoutSeconds  int64              `json:"timeoutSeconds,omitempty"`
	ExpectStatus    []string           `json:"expectStatus,omitempty"`
	Read            domain.AppRead     `json:"read"`
	Help            string             `json:"help,omitempty" lines:"many"`
}

// Digest is how a file is told from any other one.
func Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Field returns the field of that name.
func (c Content) Field(name string) (Field, bool) {
	for _, f := range c.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}
