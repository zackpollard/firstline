package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

func IsCommand(name string) bool { return name == "run_command" || name == "docker_network_connect" }

// Script is a run_command script as it's compared with another. The space around it and the kind
// of its line breaks make no difference. Everything else can.
func Script(command string) string {
	return strings.Trim(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(command), " \t\n")
}

// CommandLost reports whether a command was sent and nobody knows how it ended. That isn't a
// failure: it may have done all it should.
func (c ToolCall) CommandLost() bool {
	return IsCommand(c.Tool) && c.Status == CallFailed && c.Ran == RanUnknown
}

// Cleared reports whether somebody said yes to a call that needs it: a person, or a rule that an
// admin wrote for exactly such calls. What a rule can't give is a secret.
func (c ToolCall) Cleared() bool {
	if c.Decision == EffectAsk {
		return c.DecidedBy != "" && c.DecidedAt != nil
	}
	return c.Decision == EffectAllow && c.RuleID != ""
}

// RunnerVersion binds one command to the words shown and the runner session.
// Fixed scripts already have their own revision.
func (c ToolCall) RunnerVersion(revision string) string {
	if !IsCommand(c.Tool) || revision == "" {
		return revision
	}
	return c.Bound(revision)
}

// Bound is what RunnerVersion is for a command, for any call that needs the runner's session as proof.
func (c ToolCall) Bound(revision string) string {
	bound := []any{revision, c.ID, c.RunnerID, c.IncidentID, c.RunID, c.Actor, c.Tool, c.Class, string(c.Args), c.Reason}
	if c.NeedsAdmin() {
		// A version from before that doesn't know who may approve it. It gets another hash and refuses.
		bound = append(bound, RoleAdmin)
	}
	b, _ := json.Marshal(bound)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// OneTimeKey is a secret that a script gets for a single run, although nobody allowed it there.
type OneTimeKey struct {
	Variable string `json:"variable"`
	// Secret is its name under Secret access. It's empty for a key in a store that nobody entered.
	Secret string `json:"secret,omitempty"`
	Store  string `json:"store,omitempty"`
	Key    string `json:"key,omitempty"`
	// Called is what people call the key, when the store says so because the key doesn't.
	Called string `json:"called,omitempty"`
}

// ArgOneTimeKeys is the argument that Firstline adds to a script that needs some.
const ArgOneTimeKeys = "_oneTimeKeys"

// OneTimeKeys are the secrets that this one call would get and that aren't allowed where it runs.
func (c ToolCall) OneTimeKeys() []OneTimeKey {
	if c.Tool != "run_command" {
		return nil
	}
	var args struct {
		Keys []OneTimeKey `json:"_oneTimeKeys"`
	}
	if json.Unmarshal(c.Args, &args) != nil {
		return nil // nothing that can't be read runs
	}
	return args.Keys
}

// Quote puts a name from outside in quotation marks that it can't end, on the one line it's on.
func Quote(name string) string { return Visible(strconv.Quote(name)) }

// Title is how a key is told from others, wherever it's shown.
func (k OneTimeKey) Title() string {
	switch {
	case k.Store == "":
		return "the secret " + Visible(k.Secret)
	case k.Secret != "":
		return "the secret " + Visible(k.Secret) + ", which is the key " + Quote(k.Key) + " in the store " + Visible(k.Store)
	case k.Called != "":
		return "the key " + Quote(k.Key) + " from the store " + Visible(k.Store) + ", which calls it " + Quote(k.Called)
	}
	return "the key " + Quote(k.Key) + " from the store " + Visible(k.Store)
}

const RequestApproval = "This request needs approval every time."

// ShowRequest leaves a named request only its own arguments, without the preview and the version
// that are stored with them. Render the approval first. Any other call stays as it is.
func (c *ToolCall) ShowRequest() {
	c.AdminOnly = c.NeedsAdmin()
	if IsCommand(c.Tool) {
		c.Once = true
		return
	}
	if !strings.HasPrefix(c.Tool, "request_") || strings.Contains(c.Tool, "__") {
		return
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(c.Args, &args) != nil {
		return
	}
	delete(args, "_request")
	delete(args, "_version")
	c.Args, _ = json.Marshal(args)
	c.Once = strings.HasPrefix(c.DecisionWhy, RequestApproval) // the history can come after it
}

// Visible writes out characters a reader can't see, or that rearrange the text around
// them, so what a person approves can't look like something else.
func Visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		hidden := !unicode.IsPrint(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
		switch {
		case !hidden:
			b.WriteRune(r)
		case r > 0xFFFF:
			fmt.Fprintf(&b, `\U%08x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

var writtenCode = regexp.MustCompile(`^\\(u[0-9a-f]{4}|U[0-9a-f]{8})`)

// hiddenIn names the characters of a script that Visible writes out, and the lines they're on. A
// script can hold the same code typed out, which is something else.
func hiddenIn(script []string) string {
	where := map[string][]string{}
	for i, line := range script {
		hidden, all := map[string][]string{}, map[string]int{}
		for at, r := range line {
			code := writtenCode.FindString(line[at:])
			if shown := Visible(string(r)); shown != string(r) {
				code = shown
				hidden[code] = append(hidden[code], strconv.Itoa(all[code]+1))
			}
			all[code]++
		}
		for code, which := range hidden {
			place := strconv.Itoa(i + 1)
			if len(which) < all[code] {
				place += fmt.Sprintf(" (only number %s of %d there, the others are typed out)", strings.Join(which, " and "), all[code])
			}
			where[code] = append(where[code], place)
		}
	}
	var notes []string
	for _, code := range slices.Sorted(maps.Keys(where)) {
		lines := " on line "
		if len(where[code]) > 1 {
			lines = " on lines "
		}
		notes = append(notes, code+lines+strings.Join(where[code], ", "))
	}
	if notes == nil {
		return ""
	}
	return "Characters you can't see, shown by their code: " + strings.Join(notes, "; ")
}

func (c ToolCall) ActionName(runner string) string {
	name := Visible(c.Tool)
	if runner != "" {
		name += " on " + Visible(runner)
	}
	return name
}

// ArgumentLines keeps the stored JSON spelling, including numbers too large for a float.
func (c ToolCall) ArgumentLines() string {
	if c.Tool == SuggestRule {
		c.Args, _ = SplitMade(c.Args)
	}
	var args map[string]json.RawMessage
	if len(c.Args) > 0 && json.Unmarshal(c.Args, &args) != nil {
		return "Arguments: " + Visible(string(c.Args))
	}
	var lines []string
	if c.Tool == "run_command" { // what they stand for is among the others, or in the approval
		delete(args, "_secretVersion")
		delete(args, ArgOneTimeKeys)
	}
	if strings.HasPrefix(c.Tool, "request_") && !strings.Contains(c.Tool, "__") {
		var summary string
		if json.Unmarshal(args["_request"], &summary) == nil && summary != "" {
			lines = append(lines, summary)
		}
		delete(args, "_request")
		delete(args, "_version")
	}
	if len(args) == 0 && len(lines) == 0 {
		return "No arguments."
	}
	// A request's text shows where they go, but not always where one ends and the next begins.
	for _, name := range slices.Sorted(maps.Keys(args)) {
		lines = append(lines, Visible(name)+": "+Visible(string(args[name])))
	}
	return strings.Join(lines, "\n")
}

func (c ToolCall) ApprovalAction(runner string) string {
	if c.Tool == "docker_network_connect" {
		return c.ActionName(runner) + " (write)\nConnect once through the Docker API. A container of Docker Compose gets its service's name there too. Time limit 30 seconds.\n" + c.ArgumentLines()
	}
	if c.Tool == "run_command" {
		var a struct {
			Container, ContainerID, Image, User, UID, Command, Expected, Secrets string
			Seconds                                                              int
		}
		if json.Unmarshal(c.Args, &a) != nil {
			return c.ActionName(runner) + "\n" + c.ArgumentLines()
		}
		place := "As the runner in /\nUser: " + Visible(a.UID)
		if a.Container != "" {
			place = "Inside " + Visible(a.Container) + "\nContainer ID: " + Visible(a.ContainerID) + "\nImage: " + Visible(a.Image) + "\nUser: " + Visible(a.User)
		}
		script := strings.Split(a.Command, "\n")
		var lines []string
		for _, line := range script {
			lines = append(lines, "│ "+Visible(line))
		}
		if note := hiddenIn(script); note != "" {
			lines = append(lines, note) // without a bar, so a script can't write it
		}
		destination := Visible(runner)
		if a.Container != "" {
			destination = Visible(a.Container + " on " + runner)
		}
		once := c.OneTimeKeys()
		if a.Secrets != "" {
			for item := range strings.SplitSeq(a.Secrets, ",") {
				env, name, _ := strings.Cut(strings.TrimSpace(item), "=")
				if !slices.ContainsFunc(once, func(k OneTimeKey) bool { return k.Variable == env }) {
					lines = append(lines, "Secret "+Visible(name)+" as "+Visible(env)+" on "+destination)
				}
			}
		}
		if len(once) > 0 {
			lines = append(lines, "For this one run only, the script gets what isn't allowed on "+Visible(runner)+" otherwise:")
			for _, k := range once {
				lines = append(lines, Visible(k.Variable)+" on "+destination+" is "+k.Title())
			}
			lines = append(lines, "Only an admin can approve that, and the next run has to ask again.")
		}
		if a.Secrets != "" || len(once) > 0 {
			lines = append(lines, "The command can print or send the secret in a form Firstline doesn't recognise.")
		}
		return fmt.Sprintf("%s (dangerous)\n%s\nTime limit: %d seconds\nRun once with /bin/sh -c\n%s\nExpected: %s", c.ActionName(runner), place, a.Seconds, strings.Join(lines, "\n"), Visible(a.Expected))
	}
	return fmt.Sprintf("%s (%s)\n%s", c.ActionName(runner), Visible(string(c.Class)), c.ArgumentLines())
}

func (c ToolCall) ApprovalClaim() string {
	if c.Reason == "" {
		return ""
	}
	who := "The responder"
	if c.Actor.Kind != ActorAgent {
		who = "The API client"
	}
	return who + "'s claim, not checked: " + Visible(c.Reason)
}

func (c ToolCall) ApprovalText(runner string) string {
	if c.Merges() {
		var a struct {
			Title, Repository string
			Files             []string
		}
		if json.Unmarshal(c.Args, &a) == nil {
			return fmt.Sprintf("Waiting for an admin to approve %s in %s. Files: %s", Visible(a.Title), Visible(a.Repository), Visible(strings.Join(a.Files, ", ")))
		}
	}
	text := c.ApprovalAction(runner)
	if claim := c.ApprovalClaim(); claim != "" {
		text += "\n" + claim
	}
	return text
}
