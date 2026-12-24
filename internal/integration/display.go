package integration

import (
	"regexp"
	"slices"
	"strings"
)

// Display is what the console shows about a provider besides its name and fields. It's plain
// text, and the console decides how it looks. Everything in it is optional.
type Display struct {
	Chat *ChatSetup `json:"chat,omitempty"`
	// Ways are for a provider that can be connected in more than one way.
	Ways []Way `json:"ways,omitempty"`
	// Label is what people call it where Name would be odd, such as "Phone call".
	Label string `json:"label,omitempty"`
	// Spoken is the name in the middle of a sentence, such as "the Anthropic API".
	Spoken string `json:"spoken,omitempty"`
	// Icon is one of Icons.
	Icon string `json:"icon,omitempty"`
	// NameHelp is the help under the name of a new one.
	NameHelp   string      `json:"nameHelp,omitempty"`
	Guide      *Guide      `json:"guide,omitempty"`
	Credential *Credential `json:"credential,omitempty"`
	// Key is what people enter to say which secret in a secret store they mean.
	Key *Field `json:"key,omitempty"`
	// Place says in short where a publish target's copy goes.
	Place   []Part   `json:"place,omitempty"`
	Install *Install `json:"install,omitempty"`
	SignIn  *SignIn  `json:"signIn,omitempty"`
}

// Icons are the pictures the console has. It shows a bell for a provider without one.
var Icons = []string{"bell", "browser", "mail", "message", "phone", "send", "webhook"}

// Guide is what to do in the other tool. For an alert source, its text can hold {{address}},
// the address to send to, and with the "mapping" capability {{example}}, a message that the
// settings read, and {{config.NAME}}, one of the settings. {{address|shell}} is quoted for a
// shell and {{address|json}} for JSON or YAML.
type Guide struct {
	Steps []Step `json:"steps"`
	// Test is how to try it, and what to expect then.
	Test Step `json:"test"`
	// Notes are worth knowing, but aren't steps.
	Notes []Step `json:"notes,omitempty"`
}

// Way is one way to connect a provider. It has its own settings, and some can be in several. People
// see one at a time, the first one first. A field that's required is so in the ways that have it, and
// every way has one that no other has. So stored settings say by themselves which way they're for.
type Way struct {
	// Label ends the sentence "Connect it with ...", such as "a bot".
	Label  string   `json:"label"`
	Help   string   `json:"help,omitempty"`
	Fields []string `json:"fields"`
	// Steps are what to do in the other tool first, with what to copy.
	Steps []Step `json:"steps,omitempty"`
}

type Step struct {
	// Say is Markdown.
	Say  string `json:"say"`
	Code *Code  `json:"code,omitempty"`
}

type Code struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// Credential is what a publish target signs in with. The value of a single field is stored as
// it is, and several are stored as a JSON object with their names.
type Credential struct {
	Label  string  `json:"label"`
	Fields []Field `json:"fields"`
}

// Part is the value of one setting, after some text. Without a value, Empty stands in for
// it, and the part is left out when that's empty too. An address shows only its host.
type Part struct {
	Field  string `json:"field"`
	Before string `json:"before,omitempty"`
	Empty  string `json:"empty,omitempty"`
}

// Install is for an engine that has to be installed first.
type Install struct {
	// Before says what installing does, in Markdown.
	Before string `json:"before"`
	// After ends the sentence "NAME VERSION is ...".
	After string `json:"after"`
}

// SignIn is how an engine gets its access.
type SignIn struct {
	// Help says which way suits whom.
	Help string `json:"help"`
	Key  Key    `json:"key"`
	// Account is for an engine that people can also sign in to with their own account. The
	// command for that comes with the engine's status.
	Account *Account `json:"account,omitempty"`
}

// Key is an API key that people enter. Engines that use the same one share its Secret.
type Key struct {
	// Secret is the name the key is stored under.
	Secret string `json:"secret"`
	Label  string `json:"label"`
	Help   string `json:"help"`
}

type Account struct {
	// Name is the middle of a sentence, such as "a Claude account".
	Name string `json:"name"`
	// Before and After go around the command.
	Before string `json:"before"`
	After  string `json:"after"`
}

var placeholder = regexp.MustCompile(`{{([^{}]*)}}`)

func (d Display) problem(fields []Field) string {
	if d.Icon != "" && !slices.Contains(Icons, d.Icon) {
		return "unknown icon " + d.Icon
	}
	known := func(name string) bool {
		return slices.ContainsFunc(fields, func(f Field) bool { return f.Name == name })
	}
	if why := d.waysProblem(fields); why != "" {
		return why
	}
	if c := d.Chat; c != nil && (!known(c.Address) || c.Approval != "" && !known(c.Approval) || c.Help == "") {
		return "a chat needs its help and a field for the address"
	}
	if d.Guide != nil {
		if len(d.Guide.Steps) == 0 || d.Guide.Test.Say == "" {
			return "a guide needs steps and a way to try it"
		}
		for _, step := range slices.Concat(d.Guide.Steps, []Step{d.Guide.Test}, d.Guide.Notes) {
			text := step.Say
			if step.Say == "" || step.Code != nil && (step.Code.Label == "" || step.Code.Text == "") {
				return "a step without text"
			}
			if step.Code != nil {
				text += step.Code.Text
			}
			for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
				value, as, _ := strings.Cut(m[1], "|")
				setting, isSetting := strings.CutPrefix(value, "config.")
				exists := value == "address" || value == "example" || isSetting && known(setting)
				if !exists || as != "" && as != "shell" && as != "json" {
					return "unknown placeholder " + m[0]
				}
			}
		}
	}
	for _, p := range d.Place {
		if !known(p.Field) {
			return "no field called " + p.Field
		}
	}
	if d.Install != nil && (d.Install.Before == "" || d.Install.After == "") {
		return "installing needs both texts"
	}
	if d.SignIn != nil {
		k, a := d.SignIn.Key, d.SignIn.Account
		if d.SignIn.Help == "" || k.Secret == "" || k.Label == "" || k.Help == "" || a != nil && (a.Name == "" || a.Before == "" || a.After == "") {
			return "signing in needs all of its texts"
		}
	}
	if d.Credential != nil && (d.Credential.Label == "" || len(d.Credential.Fields) == 0) {
		return "a credential needs a label and a field"
	}
	return ""
}

// waysProblem makes sure that the settings always say which way they're for.
func (d Display) waysProblem(fields []Field) string {
	if len(d.Ways) == 0 {
		return ""
	}
	in := map[string]int{}
	labels := map[string]bool{}
	for _, w := range d.Ways {
		if w.Label == "" || labels[w.Label] || len(d.Ways) == 1 {
			return "several ways to connect need a label each"
		}
		labels[w.Label] = true
		for _, name := range w.Fields {
			in[name]++
		}
		for _, step := range w.Steps {
			if step.Say == "" || step.Code != nil && (step.Code.Label == "" || step.Code.Text == "") || placeholder.MatchString(step.Say) {
				return "a step without text, or with a placeholder"
			}
		}
	}
	own := map[string]bool{}
	for _, f := range fields {
		if in[f.Name] == 0 {
			return "no way to connect has the field " + f.Name
		}
		for _, w := range d.Ways {
			if f.Required && in[f.Name] == 1 && slices.Contains(w.Fields, f.Name) {
				own[w.Label] = true
			}
		}
		delete(in, f.Name)
	}
	if len(in) > 0 || len(own) != len(d.Ways) {
		return "each way to connect needs a required field of its own, and only fields that exist"
	}
	return ""
}

// ChatSetup is how a chat app is connected to one person's account. Everything that's required
// besides the address has to be filled in before that.
type ChatSetup struct {
	// Address is the field for the chat. A private one's is the account that was linked.
	Address string `json:"address"`
	// Unlinked stands in for the address until somebody has linked their account.
	Unlinked string `json:"-"`
	// Approval is the switch that lets its owner approve from there.
	Approval string `json:"approval"`
	Help     string `json:"help"`
	// Rooms means that the app can say which chats its bot is in, so nobody has to look for an ID.
	Rooms bool `json:"rooms,omitempty"`
}
