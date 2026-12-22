package configfile

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/zackpollard/firstline/internal/domain"
)

// Monitors writes monitors the way the files have them, or all when it's given none. Loading
// that changes nothing, once the tokens are set that only a job's address has.
func (s *Service) Monitors(ctx context.Context, ids []string) (string, error) {
	list, err := s.Store.Monitors(ctx)
	if err != nil {
		return "", err
	}
	if len(ids) > 0 {
		list = slices.DeleteFunc(list, func(m domain.Monitor) bool { return !slices.Contains(ids, m.ID) })
		if len(list) < len(ids) {
			return "", domain.ErrNotFound
		}
	}
	components, err := s.Store.Components(ctx)
	if err != nil {
		return "", err
	}
	byID := map[string]domain.Component{}
	for _, c := range components {
		byID[c.ID] = c
	}
	runners, err := s.Store.Runners(ctx)
	if err != nil {
		return "", err
	}
	out := []monitor{}
	notes, missing, names := map[string]string{}, []string{}, map[string]bool{}
	for i, m := range list {
		check, err := s.Store.Check(ctx, m.CheckID)
		if err != nil {
			return "", err
		}
		v := monitor{
			Name: m.Name, Kind: m.Kind, Config: m.Config, Slug: m.Slug, Impact: check.Impact, GraceSeconds: check.GraceSeconds, Muted: check.Muted,
			Interval: m.IntervalSeconds, Timeout: m.TimeoutSeconds, Failures: m.FailuresToFire,
		}
		if !m.Enabled {
			v.Enabled = new(false)
		}
		leaveOutDefaults(&v)
		if check.ComponentID != nil {
			c := byID[*check.ComponentID]
			if v.Component = c.Slug; !c.Managed && !slices.Contains(missing, c.Slug) {
				missing = append(missing, c.Slug)
			}
		}
		at := fmt.Sprintf("monitors[%d]", i)
		if m.RunnerID != nil {
			for _, r := range runners {
				if r.ID == *m.RunnerID && r.RevokedAt == nil {
					v.Runner = r.Name
				}
			}
			if v.Runner == "" {
				notes[at+".kind"] = "The runner that checked this is gone. Like this, Firstline checks it itself."
			}
		}
		if m.Comparing {
			notes[at+".muted"] = "It's still compared with the tool it came from. Take this out when it should count."
		}
		if m.Kind == domain.MonitorHeartbeat && m.Slug == "" {
			v.Token = "${" + variableFor(m.Name, names) + "}"
			notes[at+".token"] = "What the address of its job ends with. Firstline can't show that again, so set it in the environment."
		}
		out = append(out, v)
	}
	text, err := asYAML(map[string][]monitor{"monitors": out}, notes)
	if len(missing) > 0 {
		slices.Sort(missing)
		text = "# These components aren't in your config files yet, and have to be: " + strings.Join(missing, ", ") + "\n" + text
	}
	return text, err
}

// leaveOutDefaults drops what it would be anyway.
func leaveOutDefaults(v *monitor) {
	if v.Timeout == 10 {
		v.Timeout = 0
	}
	if v.Failures == v.Kind.DefaultFailures() {
		v.Failures = 0
	}
	if v.Config.Method == "GET" {
		v.Config.Method = ""
	}
	if v.Config.RecordType == "A" {
		v.Config.RecordType = ""
	}
}

// plain is a text that YAML can only read as that text. Others are written like in JSON.
var plain = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9/._-]*|https?://[A-Za-z0-9/._-]+)(?: [A-Za-z0-9/._-]+)*$`)

// words would be something else.
var words = []string{"y", "yes", "n", "no", "on", "off", "true", "false", "null"}

func scalar(text string) string {
	if plain.MatchString(text) && !slices.Contains(words, strings.ToLower(text)) {
		return text
	}
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(text) // a string always encodes
	return strings.TrimSpace(b.String())
}

// writer turns JSON into YAML. The names are the same, and so is their order.
type writer struct {
	strings.Builder
	in *json.Decoder
	// notes are comments, by the path of what they're about.
	notes map[string]string
}

func asYAML(v any, notes map[string]string) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	w := writer{in: json.NewDecoder(bytes.NewReader(data)), notes: notes}
	w.in.UseNumber()
	err = w.value("", "", "")
	return strings.TrimPrefix(w.String(), "\n") + "\n", err
}

// value writes the next one after its key or dash. first is what goes before the first key.
func (w *writer) value(path, indent, first string) error {
	token, err := w.in.Token()
	if err != nil {
		return err
	}
	open, inside := token.(json.Delim)
	switch {
	case !inside:
		text, ok := token.(string)
		if text = scalar(text); !ok {
			text = fmt.Sprint(token)
		}
		w.WriteString(" " + text)
		return nil
	case !w.in.More():
		w.WriteString(map[json.Delim]string{'{': " {}", '[': " []"}[open])
	}
	for n := 0; w.in.More(); n++ {
		line := "\n" + indent
		if open == '[' {
			w.WriteString(line + "-")
			if err := w.value(fmt.Sprintf("%s[%d]", path, n), indent+"  ", " "); err != nil {
				return err
			}
			continue
		}
		key, err := w.in.Token()
		if err != nil {
			return err
		}
		at := strings.TrimPrefix(fmt.Sprintf("%s.%s", path, key), ".")
		if note := w.notes[at]; note != "" {
			w.WriteString(line + "# " + note)
		}
		if n == 0 && first != "" {
			line = first
		}
		w.WriteString(line + scalar(fmt.Sprint(key)) + ":")
		if err := w.value(at, indent+"  ", ""); err != nil {
			return err
		}
	}
	_, err = w.in.Token() // the end of it
	return err
}

// variableFor makes a name for the environment variable that has a monitor's token.
func variableFor(monitor string, taken map[string]bool) string {
	word := strings.Join(strings.FieldsFunc(strings.ToUpper(monitor), func(r rune) bool {
		return r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), "_")
	word = "PING_" + cmp.Or(word, "TOKEN")
	name := word
	for n := 2; taken[name]; n++ {
		name = fmt.Sprintf("%s_%d", word, n)
	}
	taken[name] = true
	return name
}
