package integration

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// PluginRef says which plugin a provider comes from. All of it is what the plugin says about
// itself, so it's text from outside.
type PluginRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	By      string `json:"by"`
	Version string `json:"version"`
	// Revision is Firstline's own too. A form that shows a provider is only good for the installation it's from.
	Revision string `json:"revision,omitempty" doc:"Changes when the plugin is updated, or removed and installed again. The catalog of requests has the same under installed"`
	// Lineage is Firstline's own, a random number that a plugin gets when it's installed and keeps through its
	// updates. Another one with the same ID has another number, and can't open the logins of this one.
	Lineage string `json:"-"`
}

// Check says what's wrong with how a provider describes itself. The kind of a plugin's starts with
// the plugin's ID and a dot, and that of a built-in one has no dot, so neither passes for the other.
func Check(i Info) error {
	own := i.Kind
	if p := i.Plugin; p != nil {
		if !domain.PluginID.MatchString(p.ID) {
			return errors.New("invalid plugin: its ID needs 2 to 32 lowercase letters, digits and hyphens, and has to start with a letter")
		}
		if !readable(p.Name) || !readable(p.By) || !readable(p.Version) {
			return errors.New("invalid plugin: " + p.ID + " needs a name, an author and a version, without invisible characters")
		}
		var ok bool
		if own, ok = strings.CutPrefix(i.Kind, p.ID+"."); !ok {
			return fmt.Errorf("invalid integration: the kind %q has to start with %s, because it's from the plugin %s", i.Kind, p.ID+".", p.ID)
		}
	}
	if !kind.MatchString(own) {
		return fmt.Errorf("invalid integration: the kind %q needs lowercase letters, digits, hyphens and underscores, and has to start with a letter", i.Kind)
	}
	if strings.TrimSpace(i.Name) == "" || strings.TrimSpace(i.Description) == "" || i.Plugin == nil && strings.TrimSpace(i.Docs) == "" {
		return errors.New("invalid integration: " + i.Kind + " needs a name and a description")
	}
	if i.Plugin != nil && (!readable(i.Name) || i.Display.Label != "" && !readable(i.Display.Label)) {
		return errors.New("invalid integration: " + i.Kind + " has a name with invisible characters")
	}
	forms := [][]Field{i.Fields}
	if i.Display.Key != nil {
		forms = append(forms, []Field{*i.Display.Key})
	}
	if i.Display.Credential != nil {
		forms = append(forms, i.Display.Credential.Fields)
	}
	for _, fields := range forms {
		if err := checkFields(fields, i.Plugin != nil); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, c := range i.Capabilities {
		if !kind.MatchString(c.Name) || seen[c.Name] {
			return fmt.Errorf("invalid capability: %q", c.Name)
		}
		seen[c.Name] = true
	}
	if why := i.Display.problem(i.Fields); why != "" {
		return errors.New("invalid display data: " + i.Kind + ": " + why)
	}
	return nil
}

func checkFields(fields []Field, plugin bool) error {
	seen := map[string]bool{}
	for _, f := range fields {
		if !fieldName.MatchString(f.Name) || seen[f.Name] || strings.TrimSpace(f.Label) == "" {
			return fmt.Errorf("invalid field: %q", f.Name)
		}
		switch f.Type {
		case "text", "url", "secret", "number", "boolean", "select", "email", "phone":
		case "strings":
			// Only the console's form for mapping has room for it.
			if plugin {
				return fmt.Errorf("invalid field type: %q", f.Type)
			}
		default:
			return fmt.Errorf("invalid field type: %q", f.Type)
		}
		if f.Type == "secret" && !f.Secret {
			return fmt.Errorf("invalid field: %s has to be marked as a secret", f.Name)
		}
		if f.Width != "" && f.Width != "short" && f.Width != "medium" {
			return errors.New("invalid width: " + f.Name)
		}
		if (f.Type == "select") != (len(f.Options) > 0) || len(f.Options) > 0 && f.Pattern != "" {
			return errors.New("invalid choices: " + f.Name)
		}
		choices := map[string]bool{}
		for _, choice := range f.Options {
			if choice == "" || choices[choice] {
				return errors.New("invalid choice: " + f.Name)
			}
			choices[choice] = true
		}
		if _, err := regexp.Compile(f.Pattern); err != nil {
			return errors.New("invalid pattern: " + f.Name)
		}
		if f.Default != "" {
			if _, why := (Info{Fields: []Field{f}}).Check(map[string]string{f.Name: f.Default}); why != "" || f.Secret {
				return errors.New("invalid default: " + f.Name)
			}
		}
		seen[f.Name] = true
	}
	return nil
}

// readable is for a name by which people tell two things apart. There has to be one, and nothing
// in it that they can't see.
func readable(name string) bool {
	return strings.TrimSpace(name) != "" && domain.Visible(name) == name
}

// looksLike reports whether people would read one of its names and think of the other.
func (i Info) looksLike(other Info) bool {
	plain := func(name string) string { return strings.ToLower(strings.Join(strings.Fields(name), " ")) }
	for _, mine := range []string{i.Name, i.Display.Label} {
		for _, theirs := range []string{other.Name, other.Display.Label} {
			if mine != "" && plain(mine) == plain(theirs) {
				return true
			}
		}
	}
	return false
}
