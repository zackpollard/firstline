package requests

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var argName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)

func (v Settings) Spec(r Request) (domain.ToolSpec, error) {
	_, p, err := v.plan(r, nil)
	if err != nil {
		return domain.ToolSpec{}, err
	}
	description := r.Description
	if r.Runner != "" {
		description += "\nSent from the runner " + r.Runner + "."
	}
	for _, name := range p.Secrets {
		sec, _ := v.secret(name)
		if sec.Description != "" {
			description += "\nUses " + name + ". " + sec.Description
		}
	}
	props := map[string]any{}
	for name, a := range r.Args {
		prop := map[string]any{"type": "string", "description": a.Description}
		if a.Pattern != "" {
			prop["pattern"] = "^(?:" + a.Pattern + ")$"
		} else {
			prop["enum"] = a.Values
		}
		props[name] = prop
	}
	required := append([]string{}, slices.Sorted(maps.Keys(props))...)
	schema, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false})
	return domain.ToolSpec{Name: "request_" + r.Name, Class: r.Class, Description: description, Schema: schema}, nil
}

// plan checks a request and says what would be sent. Without arguments, their names stand in for
// them. What comes back first holds everything but the values of the secrets.
func (v Settings) plan(r Request, args map[string]string) (exchange.Request, exchange.Filled, error) {
	out := exchange.Request{Method: r.Method, URL: r.URL, Headers: r.Headers, Body: r.Body, Args: args, Answer: r.Answer}
	if args == nil {
		out.Args = map[string]string{}
		for name := range r.Args {
			out.Args[name] = name
		}
	}
	fail := func(format string, a ...any) (exchange.Request, exchange.Filled, error) {
		return out, exchange.Filled{}, fmt.Errorf(format, a...)
	}
	if !slug.MatchString(r.Name) || len(r.Name) > 56 || strings.TrimSpace(r.Description) == "" {
		return fail("give a lowercase slug of up to 56 characters and a description")
	}
	if !slices.Contains([]domain.ToolClass{domain.ClassRead, domain.ClassOperate, domain.ClassWrite}, r.Class) || r.Ask != "" && r.Ask != "always" && r.Ask != "policy" {
		return fail("choose a class and whether to ask every time or follow policy")
	}
	if r.Runner != "" {
		if !runnerproto.ValidID(r.Runner) {
			return fail("use an exact runner name")
		}
		if _, err := exchange.Origin(r.URL); err != nil {
			return out, exchange.Filled{}, err
		}
	}
	if args != nil && len(args) != len(r.Args) {
		return fail("give exactly the listed arguments")
	}
	for name, a := range r.Args {
		if _, collision := r.Args["firstline_"+name]; collision && slices.Contains([]string{"reason", "incident", "runner"}, name) {
			return fail("choose a different argument name for %s", name)
		}
		value, ok := args[name]
		re, err := regexp.Compile("^(?:" + a.Pattern + ")$")
		if !argName.MatchString(name) || a.Description == "" || (a.Pattern == "") == (len(a.Values) == 0) || err != nil {
			return fail("give %s a description and either values or a valid pattern", name)
		}
		if args != nil && (!ok || a.Pattern != "" && !re.MatchString(value) || a.Pattern == "" && !slices.Contains(a.Values, value)) {
			return fail("check the value of %s", name)
		}
	}
	p, err := out.Fill(nil)
	if err != nil {
		return out, p, err
	}
	out.Secrets = p.Secrets
	for _, name := range p.Secrets {
		sec, err := v.secret(name)
		if err != nil || !slices.ContainsFunc(sec.Hosts, func(h string) bool { return strings.EqualFold(h, p.Host) }) {
			return fail("secret %s isn't allowed on %s", name, p.Host)
		}
		if r.Runner != "" && !slices.Contains(sec.Runners, r.Runner) {
			return fail("secret %s isn't allowed on the runner %s", name, r.Runner)
		}
	}
	return out, p, nil
}

func (v Settings) Preview(r Request, args map[string]string) (string, error) {
	_, p, err := v.plan(r, args)
	if err != nil {
		return "", domain.Invalid("arguments", "%s", err)
	}
	lines := []string{r.Method + " " + p.Address}
	if r.Runner != "" {
		lines = append(lines, "Sent from "+r.Runner+".")
	}
	for _, name := range slices.Sorted(maps.Keys(p.Headers)) {
		lines = append(lines, "Header "+name+": "+p.Headers[name])
	}
	for _, name := range p.Secrets {
		lines = append(lines, "Send secret "+name+" to "+p.Host+".")
	}
	if p.Body != "" {
		lines = append(lines, "Body: "+p.Body)
	}
	answer := "Return status and duration"
	if r.Answer.Text {
		answer += " and up to 4 KiB of text"
	}
	for _, f := range r.Answer.Fields {
		answer += ", " + f.Name + " (" + f.Path + ")"
	}
	if len(r.Answer.Fields) > 0 {
		answer += fmt.Sprintf(", up to %d items", r.Answer.Most())
	}
	lines = append(lines, answer+".")
	for i, line := range lines {
		lines[i] = domain.Visible(line)
	}
	return strings.Join(lines, "\n"), nil
}
