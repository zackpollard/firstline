package api

import (
	"encoding/json"
	"reflect"
)

// A module and Firstline talk in heads, which are one JSON object each, with raw bytes beside them. The
// module exports ModuleExport, which begins a call, and imports what it needs from ModuleImports.
//
// What call understands never grows, not even by a key. Whatever comes later is an import of its own,
// because an older Firstline can see in the file that it doesn't have that one, and say so before
// anybody installs the module. It can't see what a module is going to say.

// Import is a function of Firstline's that a module can import, with its types as WebAssembly writes them.
type Import struct {
	Name    string
	Since   string
	In, Out []string
	Doc     string
}

const (
	// ModuleImports is where a module finds the functions in Imports. The number is the format's.
	ModuleImports = "firstline_1"
	// ModuleExport is what Firstline calls for each call, with the lengths of its head and its body.
	ModuleExport = "firstline"
)

// Imports are all that a module can have from Firstline, beside WASI preview 1.
var Imports = []Import{
	{"call", since, []string{"i32", "i32", "i32", "i32"}, []string{"i64"}, "Says something: where a head is and its length, and where a body is and its length. Returns the lengths of the answer's head and body, the head's in the upper half."},
	{"take", since, []string{"i32", "i32"}, nil, "Copies the head and the body that were announced last to these two places. The module has made room for them there."},
}

// ModuleTask is the head that a call begins with. The body beside it is the message that a source gets.
type ModuleTask struct {
	Kind     string          `json:"kind" doc:"What the plugin's file calls it."`
	Fn       string          `json:"fn" doc:"The function of its family, or tools. and the name of a tool."`
	Kinds    []string        `json:"kinds,omitempty" doc:"All kinds that the plugin's file has. If the module has others, that's a mistake at every call, so that Test finds it."`
	Tools    []string        `json:"tools,omitempty" doc:"The same for the tools of this kind."`
	Settings map[string]any  `json:"settings" type:"Record<string, string | number | boolean | null>" doc:"What somebody entered, by the type of its field. An empty one is null."`
	Unread   []string        `json:"unread,omitempty" doc:"The secrets that the code isn't given. network says where Firstline adds them."`
	State    json.RawMessage `json:"state,omitempty" type:"Record<string, any>" doc:"What the code kept earlier. It can be old or missing at any call."`
	In       json.RawMessage `json:"in,omitempty" type:"any" doc:"What the function is given, if it's given something."`
}

// ModuleRequest is the head that asks for a request. Its body is beside it.
type ModuleRequest struct {
	Op       string            `json:"op" values:"http" doc:""`
	Method   string            `json:"method" values:"GET,HEAD,POST,PUT,PATCH,DELETE" doc:""`
	URL      string            `json:"url" doc:"An address that the plugin's file lists under network."`
	Headers  map[string]string `json:"headers,omitempty" doc:"Up to 100, each name once in any spelling. Firstline adds the ones from the plugin's file."`
	Delivers json.RawMessage   `json:"delivers,omitempty" type:"\"status\" | { json: object }" doc:"This request hands the page over, and this is what a yes looks like: any 2xx, or a 2xx whose JSON holds these values."`
}

// ModuleAnswer is the head of what comes back for that. The bytes of the answer are beside it.
type ModuleAnswer struct {
	Status  int               `json:"status,omitempty" doc:"Left out if there's a problem."`
	Headers map[string]string `json:"headers,omitempty" doc:"With names in lower case. One that came more than once is joined."`
	Cookies []string          `json:"cookies,omitempty" doc:"The values of Set-Cookie one by one, because they can't be taken apart once they're joined."`
	After   int64             `json:"after,omitempty" type:"number" unit:"seconds" doc:"How long the service wants to be left alone, if it said that."`
	Problem *Problem          `json:"problem,omitempty" type:"ModuleProblem" doc:"Why there's no answer."`
}

// ModuleLine is the head that writes a line to the plugin's own page.
type ModuleLine struct {
	Op   string `json:"op" values:"log" doc:""`
	Text string `json:"text" doc:"Up to 64 KB for each call."`
}

// ModuleDone is the head that ends a call. What the function returns is beside it, as JSON, or nothing.
type ModuleDone struct {
	Op      string          `json:"op" values:"done" doc:""`
	State   json.RawMessage `json:"state,omitempty" type:"Record<string, any>" doc:"What the next call wants to find, up to 64 KB. Left out, it stays as it was."`
	Problem *ModuleProblem  `json:"problem,omitempty" type:"ModuleProblem" doc:"Something to say, and then there's no answer."`
	Crash   *string         `json:"crash,omitempty" type:"string" doc:"What went wrong in the code. It's for the plugin's own page, and then there's neither an answer nor a state."`
}

// ModuleProblem is what a script throws with problem(), and what Firstline says about a request.
type ModuleProblem struct {
	Kind  *string `json:"kind,omitempty" type:"string" values:"invalid,refused,expired,uncertain,status,no_thread,other" doc:"other, if it's left out. In what Firstline says it can be private, timeout, unreachable or too_large as well."`
	Field *string `json:"field,omitempty" type:"string" doc:"The setting that's wrong. The kind invalid needs it, and no other has one."`
	Text  string  `json:"text" doc:"The sentence that somebody reads."`
	Code  *int    `json:"code,omitempty" type:"number" doc:"The status of the answer. The kind status needs it, and no other has one."`
	After *int64  `json:"after,omitempty" type:"number" unit:"seconds" doc:"For the kind status: how long to wait, up to a day. A whole number."`
	Ours  bool    `json:"ours,omitempty" doc:"It's what Firstline said about a request or what a kit made of a status, and not the author's words."`
}

// ModuleObjects describes the heads, for the reference.
func ModuleObjects() []Object {
	var out []Object
	for _, t := range []reflect.Type{
		reflect.TypeFor[ModuleTask](), reflect.TypeFor[ModuleRequest](), reflect.TypeFor[ModuleAnswer](),
		reflect.TypeFor[ModuleLine](), reflect.TypeFor[ModuleDone](), reflect.TypeFor[ModuleProblem](),
	} {
		out = append(out, Object{t.Name(), keysOf(t)})
	}
	return out
}
