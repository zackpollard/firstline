package api

import (
	"slices"
	"strconv"
	"strings"
)

// Global is a name that the code finds without importing it.
type Global struct {
	Name  string
	Since string
	Type  string // as TypeScript writes it. A class has its members in an Object of the same name
	Doc   string
}

// Globals are what JavaScript gets on top of the language itself. The engine offers these and no
// others.
var Globals = []Global{
	{"fetch", since, "(url: string, options?: FetchOptions) => Response", "Sends a request to an address that the plugin's file lists under network, and waits for the answer. Up to 100 for each call, with 10 seconds each. It doesn't follow a redirect. If there's no answer it throws a problem. A mistake, such as an address that isn't listed or an unknown option, ends the call, and no catch sees that."},
	{"problem", since, "(text: string, options?: ProblemOptions) => Problem", "Something to say, to be thrown. Anything else that's thrown counts as a mistake in the code."},
	{"Problem", since, "class extends Error", "What problem() returns, and what fetch and expect throw."},
	{"form", since, "(fields: Record<string, string | number | boolean | (string | number | boolean)[] | undefined>) => string", "The body of a form. A list gives its name several times, and undefined is left out."},
	{"crypto.hash", since, "(name: Hash, data: Bytes) => Uint8Array", ""},
	{"crypto.hmac", since, "(name: Hash, key: Bytes, data: Bytes) => Uint8Array", ""},
	{"crypto.encrypt", since, "(name: Cipher, key: Bytes, iv: Bytes, data: Bytes) => Uint8Array", "aes-gcm puts its tag at the end, and aes-cbc has the padding of PKCS 7."},
	{"crypto.decrypt", since, "(name: Cipher, key: Bytes, iv: Bytes, data: Bytes) => Uint8Array", ""},
	{"crypto.sign", since, "(name: Signature, pem: Bytes, data: Bytes) => Uint8Array", "A signature as a JWT has it. For ES256 that's r and s."},
	{"crypto.random", since, "(bytes: number) => Uint8Array", "Up to 65,536 of them."},
	{"crypto.getRandomValues", since, "(into: Uint8Array) => Uint8Array", ""},
	{"btoa", since, "(text: string) => string", "As in a browser."},
	{"atob", since, "(base64: string) => string", "As in a browser."},
	{"TextEncoder", since, "class", "As in a browser."},
	{"TextDecoder", since, "class", "As in a browser, for UTF-8 only."},
	{"Uint8Array.fromHex", since, "(hex: string) => Uint8Array", "As in the standard."},
	{"Uint8Array.fromBase64", since, "(base64: string, options?: { alphabet?: \"base64\" | \"base64url\" }) => Uint8Array", "As in the standard."},
	{"console.log", since, "(...values: unknown[]) => void", "Goes to the plugin's own page, which keeps the first 8 KB of each call. More than 64 KB ends up nowhere."},
}

// Type is a name for a type in the tables.
type Type struct {
	Name  string
	Since string
	Type  string // as TypeScript writes it
	Doc   string
}

// Hashes, Ciphers and Signatures are the names that crypto knows.
var (
	Hashes     = []string{"sha256", "sha512", "sha1"}
	Ciphers    = []string{"aes-gcm", "aes-cbc"}
	Signatures = []string{"RS256", "ES256"}
)

// Types are the ones that the other tables name and that no Object describes.
var Types = []Type{
	{"Hash", since, oneOf(Hashes), ""},
	{"Cipher", since, oneOf(Ciphers), ""},
	{"Signature", since, oneOf(Signatures), ""},
	{"Bytes", since, "string | Uint8Array", "A text stands for its bytes in UTF-8. Anything else is a mistake, undefined too."},
}

func oneOf(names []string) string {
	quoted := slices.Clone(names)
	for i, name := range quoted {
		quoted[i] = strconv.Quote(name)
	}
	return strings.Join(quoted, " | ")
}

// FetchOptions is the second argument of fetch.
type FetchOptions struct {
	Method   string            `json:"method,omitempty" values:"GET,HEAD,POST,PUT,PATCH,DELETE" doc:"POST with a body and GET without one, if it's left out."`
	Headers  map[string]string `json:"headers,omitempty" doc:"Up to 100. Firstline adds the ones from the plugin's file."`
	Body     []byte            `json:"body,omitempty" type:"string | Uint8Array" doc:"Up to 2 MB."`
	Delivers *Yes              `json:"delivers,omitempty" type:"\"status\" | { json: object }" doc:"This request hands the page over, and this is what a yes looks like: any 2xx, or a 2xx whose JSON holds these values."`
}

// ProblemOptions is the second argument of problem. What doesn't belong together is a mistake.
type ProblemOptions struct {
	Kind  string  `json:"kind,omitempty" values:"invalid,refused,expired,uncertain,status,no_thread,other" doc:"other, if it's left out."`
	Field string  `json:"field,omitempty" doc:"The setting that's wrong. The kind invalid needs it, and no other has one."`
	Code  int     `json:"code,omitempty" doc:"The status of the answer. The kind status needs it, and no other has one."`
	After float64 `json:"after,omitempty" unit:"seconds" doc:"For the kind status: how long to wait, up to a day."`
}

// Nothing in Go is one of these, so they're only described.
var inGlobals = []Object{
	{Name: "Response", Keys: []Key{
		{Name: "status", Type: "number", Required: true, Since: since, Doc: ""},
		{Name: "ok", Type: "boolean", Required: true, Since: since, Doc: "Whether the status is a 2xx."},
		{Name: "headers", Type: "{ get(name: string): string | null, has(name: string): boolean, getSetCookie(): string[] }", Required: true, Since: since, Doc: "A name can be in any case. get joins what comes more than once, and getSetCookie has the cookies one by one."},
		{Name: "text", Type: "() => string", Required: true, Since: since, Doc: ""},
		{Name: "json", Type: "() => any", Required: true, Since: since, Doc: "Throws a problem of the kind uncertain if it isn't JSON."},
		{Name: "bytes", Type: "() => Uint8Array", Required: true, Since: since, Doc: ""},
		{Name: "expect", Type: "(say?: Record<string, string>) => Response", Required: true, Since: since, Doc: `Throws a problem of the kind status for anything but a 2xx, with the text for that status: { 401: "…", other: "…" }.`},
	}},
	{Name: "Problem", Keys: []Key{
		{Name: "message", Type: "string", Required: true, Since: since, Doc: "The text."},
		{Name: "kind", Type: "string", Required: true, Since: since, Doc: "Out of fetch come private (the address is in a network that this plugin can't reach), timeout, unreachable and too_large, and invalid with the field if a setting can't be sent.",
			Values: ProblemKinds()},
		{Name: "field", Type: "string", Since: since, Doc: "For invalid: the setting that's wrong."},
		{Name: "code", Type: "number", Since: since, Doc: "For status: the status of the answer."},
		{Name: "after", Type: "number", Unit: "seconds", Since: since, Doc: "For status: how long the service wants to be left alone, if it said that."},
	}},
	{Name: "TextEncoder", Keys: []Key{
		{Name: "encoding", Type: "string", Required: true, Since: since, Doc: "utf-8"},
		{Name: "encode", Type: "(text?: string) => Uint8Array", Required: true, Since: since, Doc: ""},
	}},
	{Name: "TextDecoder", Keys: []Key{
		{Name: "constructor", Type: "(name?: string, options?: { fatal?: boolean })", Required: true, Since: since, Doc: "With fatal it throws for bytes that aren't UTF-8. Otherwise they become a question mark in a diamond."},
		{Name: "encoding", Type: "string", Required: true, Since: since, Doc: "utf-8"},
		{Name: "fatal", Type: "boolean", Required: true, Since: since, Doc: ""},
		{Name: "decode", Type: "(data?: Uint8Array | ArrayBuffer) => string", Required: true, Since: since, Doc: ""},
	}},
	{Name: "Uint8Array", Keys: []Key{
		{Name: "toHex", Type: "() => string", Required: true, Since: since, Doc: "This and the next one are as in the standard."},
		{Name: "toBase64", Type: "(options?: { alphabet?: \"base64\" | \"base64url\", omitPadding?: boolean }) => string", Required: true, Since: since, Doc: ""},
	}},
}

// ProblemKinds are all that there are, whoever made the problem.
func ProblemKinds() []string {
	return slices.Concat(ValuesOf[ProblemOptions]("kind"), []string{Private, Timeout, Unreachable, TooLarge})
}
