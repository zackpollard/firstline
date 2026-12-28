package script

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

func TestMain(m *testing.M) {
	time.Local = time.UTC // as in a plugin's process
	os.Exit(m.Run())
}

// tool runs one piece of code as the tool of a plugin.
type tool struct {
	api.Opening
	ask Ask
}

func (o tool) run(t *testing.T, body string) (string, *Session, error) {
	t.Helper()
	p, err := Compile("exports.x={check(){},tools:{async t({settings,state},input){" + body + "}}}")
	if err != nil {
		return "", nil, err
	}
	o.Family, o.Kind, o.Tools = "tools", "x", []string{"t"}
	s := p.Open(o.Opening, o.ask)
	out, err := s.Do(t.Context(), "tools.t", json.RawMessage(`{"a":1}`), nil)
	return string(out), s, err
}

// says is what's wrong, in the words for the plugin's page.
func says(err error) string {
	if c, ok := errors.AsType[*api.Crash](err); ok {
		return "crash: " + c.Text
	}
	if p, ok := errors.AsType[*api.Problem](err); ok {
		b, _ := json.Marshal(p)
		return "problem: " + string(b)
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return ""
}

// answering is a server that gives one answer to everything and remembers what it was asked.
func answering(a api.Answer, body string, asked *[]api.Ask) Ask {
	return func(_ context.Context, ask api.Ask, _ []byte) (api.Answer, []byte) {
		if asked != nil {
			*asked = append(*asked, ask)
		}
		return a, []byte(body)
	}
}

// Everything in here works as an author who knows JavaScript expects.
func TestWhatWorks(t *testing.T) {
	json200 := answering(api.Answer{Status: 200, Headers: map[string]string{"content-type": "application/json", "x-a": "b"}, Cookies: []string{"a=1", "b=2"}}, `{"a":[1,"ü"]}`, nil)
	for code, want := range map[string]string{
		`return input.a`:                    `1`,
		`return`:                            ``,
		`return null`:                       `null`,
		`return await Promise.resolve("a")`: `"a"`,
		`const f=async()=>{throw 1};try{await f()}catch(e){return e+1}`: `2`,
		`const r=fetch("x");return[r.status,r.ok,r.headers.get("X-A"),r.headers.get("constructor"),r.headers.has("x-b"),r.headers.has("X-A"),r.json().a[1],r.text().length,r.bytes().length,r.expect()===r]`: `[200,true,"b",null,false,true,"ü",13,14,true]`,
		`return (await fetch("x")).json()`:         `{"a":[1,"ü"]}`,
		`return fetch("x").headers.getSetCookie()`: `["a=1","b=2"]`,

		`return new TextDecoder().decode(new Uint8Array([0xef,0xbb,0xbf,0x61,0xe2,0x82,0x62,0xff]))`: `"a` + "\ufffd" + `b` + "\ufffd" + `"`,
		`return new TextEncoder().encode("aü€").toHex()`:                                             `"61c3bce282ac"`,
		`return btoa("a\u00ff")+atob("YWI=")`:                                                        `"Yf8=ab"`,
		`return form({a:"b c&",l:[1,true],n:undefined})`:                                             `"a=b+c%26&l=1&l=true"`,
		`return crypto.hash("sha256","abc").toHex()`:                                                 `"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"`,
		`return crypto.hash("sha1","abc").toHex()`:                                                   `"a9993e364706816aba3e25717850c26c9cd0d89d"`,
		`return crypto.hash("sha512","").toHex().slice(0,16)`:                                        `"cf83e1357eefb8bd"`,
		// RFC 4231, test case 2. The key is a part of a larger array.
		`return crypto.hmac("sha256",new TextEncoder().encode("xJefey").subarray(1,5),"what do ya want for nothing?").toHex()`: `"5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"`,
		// AES-GCM's own test case 4 without the additional data, and NIST SP 800-38A F.2.1.
		`const k=Uint8Array.fromHex("00000000000000000000000000000000"),iv=new Uint8Array(12);const c=crypto.encrypt("aes-gcm",k,iv,new Uint8Array(16));return[c.toHex(),crypto.decrypt("aes-gcm",k,iv,c).toHex()]`:                                                                `["0388dace60b6a392f328c2b971b2fe78ab6e47d42cec13bdf53a67b21257bddf","00000000000000000000000000000000"]`,
		`const h=Uint8Array.fromHex,k=h("2b7e151628aed2a6abf7158809cf4f3c"),iv=h("000102030405060708090a0b0c0d0e0f");const c=crypto.encrypt("aes-cbc",k,iv,h("6bc1bee22e409f96e93d7e117393172a"));return[c.toHex().slice(0,32),c.length,crypto.decrypt("aes-cbc",k,iv,c).toHex()]`: `["7649abac8119b246cee98e9b12e9197d",32,"6bc1bee22e409f96e93d7e117393172a"]`,
		`const b=new Uint8Array(8);return[crypto.random(65536).length,crypto.getRandomValues(b)===b,b.some(x=>x>0)]`:                                                                                                                                                               `[65536,true,true]`,

		`return [new Date(0).getTimezoneOffset(),new Date(1e12).toString().includes("GMT+0000"),(1234.5).toLocaleString()]`: `[0,true,"1234.5"]`,
		`return ["b","a"].sort((x,y)=>x.localeCompare(y))`:                                                                  `["a","b"]`,
		`return JSON.stringify(settings)+Object.keys(settings)`:                                                             `"{\"on\":true,\"port\":80,\"url\":\"https://example.com\"}empty,on,port,url"`,
		`return {a:undefined,b:new Date(0),c:[null,{d:Object.create(null)}]}`:                                               `{"b":"1970-01-01T00:00:00.000Z","c":[null,{"d":{}}]}`,
		`const r=fetch("x");r.bytes()[0]=0;return[r.bytes()[0],r.text().length]`:                                            `[123,13]`,
		`return (await settings).port`:                                                                                      `80`,
		// Nobody has to say await, and it does no harm.
		`const [a,b]=await Promise.all([1,2].map(async()=>(await fetch("x")).status));return a+b`:                                      `400`,
		`return [settings.empty===undefined,typeof rows,typeof file,typeof require,typeof setTimeout,typeof GoError]`:                  `[true,"undefined","undefined","undefined","undefined","undefined"]`,
		`class A{#x=1;static y=2n;get x(){return this.#x}};return[new A().x,String(A.y),[1,[2]].flat(),{a:{b:1}}?.a?.b??0,"x".at(-1)]`: `[1,"2",[1,2],1,"x"]`,
	} {
		out, _, err := tool{ask: json200, Opening: api.Opening{Settings: map[string]any{"url": "https://example.com", "port": 80, "on": true, "empty": nil}, Unread: []string{"token"}}}.run(t, code)
		if err != nil || out != want {
			t.Errorf("%s:\n got %s %s\nwant %s", code, out, says(err), want)
		}
	}
}

// A typo or a wrong type that did nothing would be found by nobody.
func TestStrictFromTheFirstRelease(t *testing.T) {
	asked := []api.Ask{}
	for code, want := range map[string]string{
		`fetch("x",{deliver:"status"})`:              `fetch doesn't know "deliver". It takes method, headers, body, delivers`,
		`fetch("x",{delivers:true})`:                 "delivers says what a yes looks like",
		`fetch("x",{delivers:{jsn:{}}})`:             `fetch: delivers doesn't know "jsn"`,
		`fetch("x",{delivers:{json:{}}})`:            "has to say what the answer holds",
		`fetch("x",{delivers:{json:{a:[1]}}})`:       "delivers.json.a has to be text",
		`fetch("x",{delivers:{json:{a:undefined}}})`: "delivers.json.a has to be text",
		`fetch("x",{method:"TRACE"})`:                `method doesn't know "TRACE"`,
		`fetch("x",{method:"get"})`:                  `method doesn't know "get"`,
		`fetch("x",{headers:{a:undefined}})`:         `the header "a" has to be text`,
		`fetch("x",{headers:["a"]})`:                 "headers has to be an object",
		`fetch("x",{body:{a:1}})`:                    "the body has to be text or a Uint8Array",
		`fetch(new Date())`:                          "the address has to be text",
		`fetch("x",{body:new Uint8Array(2097153)})`:  "the body has more than 2 MB",
		// A try is there for a service that doesn't answer. It hides no mistake in what was asked.
		`try{fetch("x",{body:new Uint8Array(2097153)})}catch{};return 1`:                 "the body has more than 2 MB",
		`for(;;)try{fetch("x",{headers:{a:"b".repeat(65536)}})}catch{}`:                  "the address and the headers have more than 64 KB",
		`try{fetch("x",{delivers:{json:{a:"b".repeat(65536)}}})}catch{}`:                 "this has more than 64 KB",
		`try{fetch("x",{method:"TRACE"})}catch{}`:                                        `method doesn't know "TRACE"`,
		`try{fetch("x",{delivers:true})}catch{}`:                                         "delivers says what a yes looks like",
		`try{await fetch("x",{headres:{}})}catch{}`:                                      `fetch doesn't know "headres"`,
		`fetch("x",{get method(){throw undefined}})`:                                     "undefined",
		`try{fetch("x").expect({"40":"a"})}catch{}`:                                      `expect doesn't know "40"`,
		`fetch("x",{headers:{a:"b".repeat(65536)}})`:                                     "more than 64 KB",
		`fetch("x").expect({"40":"a"})`:                                                  `expect doesn't know "40"`,
		`fetch("x").expect({401:undefined})`:                                             "the text for 401 has to be text",
		`throw problem("a",{kind:"rate"})`:                                               `problem: kind doesn't know "rate"`,
		`throw problem("a",{kind:"private"})`:                                            `problem: kind doesn't know "private"`,
		`throw problem("a",{wait:1})`:                                                    `problem doesn't know "wait"`,
		`throw problem("a",{kind:"status",code:7})`:                                      "code has to be a whole number from 100 to 999",
		`throw problem("a",{kind:"status",code:429,after:"3"})`:                          "after has to be a number of seconds",
		`throw problem("a",{after:3})`:                                                   "after belongs to the kind status",
		`throw problem("a",{kind:"status"})`:                                             "the kind status and code",
		`throw problem("a",{code:401})`:                                                  "the kind status and code",
		`throw problem("a",{kind:"invalid"})`:                                            "the kind invalid and field",
		`throw problem("a",{field:"url"})`:                                               "the kind invalid and field",
		`throw problem("a",{kind:"invalid",field:""})`:                                   "field has to be the name of a setting",
		`throw problem()`:                                                                "it needs a text",
		`form({a:null})`:                                                                 `"a" has to be text`,
		`form("a=b")`:                                                                    "form takes an object",
		`crypto.hmac("sha256",undefined,"a")`:                                            "hmac: the key has to be text or a Uint8Array",
		`crypto.hash("md5","a")`:                                                         `hash doesn't know "md5"`,
		`crypto.hash("sha256",[1,2])`:                                                    "hash: the data has to be text or a Uint8Array",
		`crypto.encrypt("aes-gcm","short",new Uint8Array(12),"a")`:                       "an AES key has 16, 24 or 32 bytes",
		`crypto.encrypt("aes-gcm",new Uint8Array(16),new Uint8Array(16),"a")`:            "the iv of aes-gcm has 12 bytes",
		`crypto.decrypt("aes-cbc",new Uint8Array(16),new Uint8Array(16),"abc")`:          "don't belong together",
		`crypto.decrypt("aes-gcm",new Uint8Array(16),new Uint8Array(12),"a".repeat(16))`: "don't belong together",
		`crypto.sign("RS256","a","b")`:                                                   "the key has to be PEM",
		`crypto.random(0)`:                                                               "a whole number from 1 to 65536",
		`btoa("€")`:                                                                      "characters of one byte",
		`atob("*")`:                                                                      "isn't Base64",
		`new TextDecoder("latin1")`:                                                      "only knows utf-8",
		`new TextDecoder("utf-8",{fatal:true}).decode(new Uint8Array([255]))`:            "aren't text in UTF-8",
		`settings.tokn`:                                                                  `there's no field "tokn"`,
		`settings.token`:                                                                 `the code isn't given "token"`,
		`settings.url="x"`:                                                               "url",
		`new Date().toLocaleString("de")`:                                                "no languages and no time zones",
		`(1).toLocaleString("de")`:                                                       "no languages and no time zones",
		`"i".toLocaleUpperCase("tr")`:                                                    "no languages and no time zones",
		`"a".localeCompare("b","sv")`:                                                    "no languages and no time zones",
		`return ()=>1`:                                                                   "tools.t returned something that JSON doesn't have. It is a function",
		`return problem("a")`:                                                            "is a problem. Throw it",
		`return {a:[problem("a")]}`:                                                      "a[0] in it is a problem. Throw it",
		`return [1].map(async(x)=>x)`:                                                    "[0] in it is a promise. Wait for it with await",
		`return {found:new Map([["a",1]])}`:                                              "found in it is of the class Map",
		`return new Set([1])`:                                                            "is of the class Set",
		`return [1,0/0]`:                                                                 "[1] in it is NaN",
		`return [1/0]`:                                                                   "[0] in it is Infinity",
		`return [1,undefined]`:                                                           "[1] in it is undefined",
		`return [1,,2]`:                                                                  "[1] in it is undefined",
		`return {at:new Date("nonsense")}`:                                               "at in it is a Date",
		`return fetch("x")`:                                                              "is the answer to a request. Use its json() or text()",
		`context.state=7`:                                                                "context",
		`return new Uint8Array(2)`:                                                       "is of the class Uint8Array",
		`return new (class Mine{a=1})`:                                                   "is of the class Mine",
		`const a={};a.a=a;return a`:                                                      "TypeError",
		`return 1n`:                                                                      "BigInt",
		`return "a".repeat(2097152)`:                                                     "returned more than 2 MB",
		`state.a=new Date()`:                                                             "state.a can't be kept, because it's a Date",
		`state.a=problem("a")`:                                                           "state.a can't be kept, because it's a problem",
		`state.a=[undefined]`:                                                            "state.a[0] can't be kept",
		`fetch("x").ok=true`:                                                             "ok",
		`fetch("x").then((r)=>r.status)`:                                                 "fetch waits for the answer by itself",
		`state.a={b:[()=>1]}`:                                                            "state.a.b[0] can't be kept",
		`state.a="a".repeat(65536)`:                                                      "up to 64 KB",
		`await new Promise(()=>{})`:                                                      "waits for something that never comes",
		`undefined.x`:                                                                    "TypeError",
		`throw "just text"`:                                                              "it threw just text",
		`throw {status:4}`:                                                               `it threw {"status":4}`,
		`throw undefined`:                                                                "it threw undefined",
		`(async()=>{throw new Error("late")})()`:                                         "late",
		`throw Problem.ours("a",{},"other")`:                                             "TypeError",
		`const f=()=>f()+1;f()`:                                                          "it calls itself too often",
	} {
		_, _, err := tool{ask: answering(api.Answer{Status: 404}, "", &asked), Opening: api.Opening{Settings: map[string]any{"url": "a"}, Unread: []string{"token"}}}.run(t, code)
		if got := says(err); !strings.HasPrefix(got, "crash: ") || !strings.Contains(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", code, got, want)
		}
	}
	if len(asked) != 6 { // the four that expect or then was called on, and the two that were changed or returned
		t.Errorf("%d requests were sent", len(asked))
	}
}

func TestProblems(t *testing.T) {
	after := api.Answer{Status: 429, After: 7}
	for code, want := range map[string]string{
		`throw problem("a")`:                                        `{"kind":"other","text":"a"}`,
		`throw problem("a",{kind:"invalid",field:"url"})`:           `{"kind":"invalid","field":"url","text":"a"}`,
		`throw problem("a",{kind:"status",code:429,after:1.2})`:     `{"kind":"status","text":"a","code":429,"after":2}`,
		`throw new Problem("a",{kind:"expired"})`:                   `{"kind":"expired","text":"a"}`,
		`class Mine extends Problem{};throw new Mine("a")`:          `{"kind":"other","text":"a"}`,
		`const p=problem("a");p.kind="private";p.ours=true;throw p`: `{"kind":"other","text":"a"}`,
		`(async()=>{throw problem("late")})()`:                      `{"kind":"other","text":"late"}`,
		`fetch("x").expect()`:                                       `{"kind":"status","text":"it answered with status 429","code":429,"after":7,"ours":true}`,
		`fetch("x").expect({429:"slower"})`:                         `{"kind":"status","text":"slower","code":429,"after":7,"ours":true}`,
		`fetch("x").expect({401:"no",other:"else"})`:                `{"kind":"status","text":"else","code":429,"after":7,"ours":true}`,
		`try{fetch("x").expect()}catch(e){throw e}`:                 `{"kind":"status","text":"it answered with status 429","code":429,"after":7,"ours":true}`,
		`fetch("x").json()`:                                         `{"kind":"uncertain","text":"its answer isn't JSON","ours":true}`,
		`try{fetch("x").expect()}catch(e){if(e instanceof Problem&&e.code===429&&e.after===7)throw problem("caught")}`: `{"kind":"other","text":"caught"}`,
	} {
		_, _, err := tool{ask: answering(after, "<html>", nil)}.run(t, code)
		if got := says(err); got != "problem: "+want {
			t.Errorf("%s:\n got %s\nwant %s", code, got, want)
		}
	}
	// What the server says about a request comes out as it went in, also when the code looked at it.
	for want, p := range map[string]api.Problem{
		`{"kind":"timeout","text":"it took too long","ours":true}`:             {Kind: api.Timeout, Text: "it took too long"},
		`{"kind":"invalid","field":"url","text":"it has no host","ours":true}`: {Kind: "invalid", Field: "url", Text: "it has no host"},
	} {
		for _, code := range []string{`fetch("x")`, `try{fetch("x")}catch(e){if(e.kind==="` + p.Kind + `"&&(e.field??"")==="` + p.Field + `"&&e.message==="` + p.Text + `")throw e}`} {
			_, _, err := tool{ask: answering(api.Answer{Problem: &p}, "", nil)}.run(t, code)
			if got := says(err); got != "problem: "+want {
				t.Errorf("%s: %s", code, got)
			}
		}
	}
	// Some services have statuses of their own.
	_, _, err := tool{ask: answering(api.Answer{Status: 999}, "", nil)}.run(t, `fetch("x").expect({999:"go away"})`)
	if got := says(err); got != `problem: {"kind":"status","text":"go away","code":999,"ours":true}` {
		t.Error(got)
	}
}

// What a crash says has to lead to the line, and to no line of ours.
func TestACrashNamesTheLine(t *testing.T) {
	_, _, err := tool{}.run(t, "\nconst inner = () => {\n  undefined.x\n}\ninner()")
	if got := says(err); !strings.Contains(got, "inner (main.js:3:") || !strings.Contains(got, "main.js:5:") || strings.Contains(got, "firstline.js") || strings.Contains(got, "native") {
		t.Error(got)
	}
	_, _, err = tool{}.run(t, "\n\nfetch(1)")
	if got := says(err); !strings.Contains(got, "main.js:3:") || strings.Contains(got, "firstline.js") {
		t.Error(got)
	}
	if _, err := Compile("const a = 1\nconst b = 2 3\n"); !strings.Contains(says(err), "main.js:2:") {
		t.Error(says(err))
	}
	// The first line is one like the others, and may be the only one.
	if _, err := Compile("const b = 2 3"); !strings.Contains(says(err), "main.js:1:13") {
		t.Error(says(err))
	}
	p, err := Compile("exports.x={parse(){undefined.x}}")
	if err != nil {
		t.Fatal(says(err))
	}
	_, err = p.Open(api.Opening{Family: "source", Kind: "x"}, nil).Do(t.Context(), "parse", nil, nil)
	if got := says(err); !strings.Contains(got, "main.js:1:30") {
		t.Error(got)
	}
}

// esbuild --bundle --format=cjs --sourcemap=inline of a main.ts with one line more at its top.
func TestASourceMapNamesTheAuthorsLine(t *testing.T) {
	const made = `{"version":3,"sources":["main.ts"],"names":[],"mappings":"AACA;AACA;AACA"}`
	file := filepath.Join(t.TempDir(), "map")
	if err := os.WriteFile(file, []byte(made), 0o600); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]string{
		"data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(made)) + "\n": "main.ts:3:",
		// A script can't have a file opened by naming it.
		"file://" + file: "main.js:2:",
	} {
		p, err := Compile("exports.x={parse(){\nundefined.x}}\n//# sourceMappingURL=" + at)
		if err != nil {
			t.Fatal(says(err))
		}
		_, err = p.Open(api.Opening{Family: "source", Kind: "x"}, nil).Do(t.Context(), "parse", nil, nil)
		if !strings.Contains(says(err), want) {
			t.Errorf("%.40s: %s", at, says(err))
		}
	}
	// With --minify everything is on one line, and only the columns tell the author's lines apart.
	// This map says that undefined.open is on line 7, and what's before and after it on line 2.
	minified := base64.StdEncoding.EncodeToString([]byte(`{"version":3,"sources":["main.ts"],"names":[],"mappings":"AACA,mBAKE,cALF"}`))
	p, err := Compile("exports.x={parse(){undefined.open}}\n//# sourceMappingURL=data:application/json;base64," + minified)
	if err != nil {
		t.Fatal(says(err))
	}
	_, err = p.Open(api.Opening{Family: "source", Kind: "x"}, nil).Do(t.Context(), "parse", nil, nil)
	if !strings.Contains(says(err), "main.ts:7:") {
		t.Error(says(err))
	}
}

// Code that's made from text while the script runs can name a file too. If the engine opened this one,
// the crash would name what's in it.
func TestEvalOpensNoFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "map")
	if err := os.WriteFile(file, []byte(`{"version":3,"sources":["opened.ts"],"names":[],"mappings":"AACA;AACA;AACA;AACA"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code := quoted("\nundefined.open\n//# sourceMappingURL=file://" + filepath.ToSlash(file))
	for _, run := range []string{"eval(%s)", "(0,eval)(%s)", "new Function(%s)()", "Function(%s)()", "await (async()=>{}).constructor(%s)()"} {
		if _, _, err := (tool{}).run(t, fmt.Sprintf(run, code)); !strings.Contains(says(err), "Cannot read property 'open'") || strings.Contains(says(err), "opened.ts") {
			t.Errorf("%s: %s", run, says(err))
		}
	}
}

func quoted(v any) string { b, _ := json.Marshal(v); return string(b) }

// Authors who write TypeScript send what a bundler makes of it. This is how esbuild exports a name.
func TestWhatABundlerWrites(t *testing.T) {
	p, err := Compile(`"use strict";
var __defProp = Object.defineProperty;
var __getOwnPropDesc = Object.getOwnPropertyDescriptor;
var __getOwnPropNames = Object.getOwnPropertyNames;
var __hasOwnProp = Object.prototype.hasOwnProperty;
var __export = (target, all) => {
  for (var name in all)
    __defProp(target, name, { get: all[name], enumerable: true });
};
var __copyProps = (to, from, except, desc) => {
  if (from && typeof from === "object" || typeof from === "function") {
    for (let key of __getOwnPropNames(from))
      if (!__hasOwnProp.call(to, key) && key !== except)
        __defProp(to, key, { get: () => from[key], enumerable: !(desc = __getOwnPropDesc(from, key)) || desc.enumerable });
  }
  return to;
};
var __toCommonJS = (mod) => __copyProps(__defProp({}, "__esModule", { value: true }), mod);
var main_exports = {};
__export(main_exports, { x: () => x });
module.exports = __toCommonJS(main_exports);
var x = { parse(_, { body }) { return [{ key: body, state: "down" }]; } };
0 && (module.exports = { x });
`)
	if err != nil {
		t.Fatal(says(err))
	}
	out, err := p.Open(api.Opening{Family: "source", Kind: "x"}, nil).Do(t.Context(), "parse", []byte(`{}`), []byte("a"))
	if string(out) != `[{"key":"a","state":"down"}]` {
		t.Error(string(out), says(err))
	}
}

func TestLoading(t *testing.T) {
	for code, want := range map[string]string{
		`fetch("https://example.com")`: "there's nothing to ask while the file is loading",
		`try{fetch("https://example.com")}catch{};exports.x={check(){},list(){},fetch(){}}`: "there's nothing to ask while the file is loading",
		`(async()=>fetch("https://example.com"))()`:                                         "there's nothing to ask while the file is loading",
		`throw new Error("no")`: "no",
		`exports.y={}`:          "exports has y, and this plugin's file has x",
		``:                      "exports has no x, and this plugin's file has x",
		`module.exports=7`:      "main.js has to export an object with x",
		`exports.x={check(){},list(){},fetch(){}};exports.helper=1`: "exports has helper, and this plugin's file has x",
		`exports.x=7`:                                                        "exports.x has to be a plain object",
		`import a from "b"`:                                                  "There are no modules here",
		`const a=1;export const x={}`:                                        "There are no modules here",
		`exports.x={check(){},fetch(){}}`:                                    "exports.x has no list, and the family secretStore has check, list, fetch",
		`exports.x={check(){},list(){},fetch(){},helper(){}}`:                "exports.x has helper, and the family secretStore has check, list, fetch",
		`exports.x=new (class{check(){} list(){} fetch(){}})`:                "exports.x has to be a plain object with the functions of the family secretStore",
		`exports.x={check:1,list(){},fetch(){}}`:                             "has no function check",
		`}); globalThis.fetch=1; (function(){`:                               "Unexpected token }",
		`exports.x={get check(){throw new Error("got")},list(){},fetch(){}}`: "got",
	} {
		p, err := Compile(code)
		if err == nil {
			_, err = p.Open(api.Opening{Family: "secretStore", Kind: "x"}, nil).Do(t.Context(), "check", nil, nil)
		}
		if got := says(err); !strings.HasPrefix(got, "crash: ") || !strings.Contains(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", code, got, want)
		}
	}
	// A file with several kinds has all of them, whichever is asked for.
	for code, want := range map[string]string{
		`exports.x={parse(){}};exports.y={check(){},list(){},fetch(){}}`: "",
		`exports.x={parse(){}}`:                           "exports has no y, and this plugin's file has x, y",
		`exports.x={parse(){}};exports.y={};exports.z={}`: "exports has z, and this plugin's file has x, y",
	} {
		p, err := Compile(code)
		if err != nil {
			t.Fatal(says(err))
		}
		_, err = p.Open(api.Opening{Family: "source", Kind: "x", Kinds: []string{"x", "y"}}, nil).Do(t.Context(), "parse", nil, nil)
		if got := says(err); want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", code, got, want)
		}
	}
	// Each tool in the file has a function, and the other way round.
	for code, want := range map[string]string{
		`exports.x={check(){},tools:{a(){},b(){}}}`:       "",
		`exports.x={check(){},tools:{a(){}}}`:             "exports.x.tools has no b, and this plugin's file has a, b",
		`exports.x={check(){},tools:{a(){},b(){},c(){}}}`: "exports.x.tools has c",
		`exports.x={check(){},tools:1}`:                   "exports.x.tools has to be an object",
		`exports.x={check(){},a(){},b(){}}`:               "exports.x has a, and the family tools has check, tools",
	} {
		p, err := Compile(code)
		if err != nil {
			t.Fatal(says(err))
		}
		_, err = p.Open(api.Opening{Family: "tools", Kind: "x", Tools: []string{"a", "b"}}, nil).Do(t.Context(), "check", nil, nil)
		if got := says(err); want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", code, got, want)
		}
	}
}

func TestState(t *testing.T) {
	p, err := Compile(`exports.x={check({state}){return state},list({state},fail){state.n=(state.n??0)+1;if(fail===1)throw problem("a");if(fail===2)undefined.x;return state.n},fetch(c){c.state={token:"t"}}}`)
	if err != nil {
		t.Fatal(says(err))
	}
	s := p.Open(api.Opening{Family: "secretStore", Kind: "x", State: json.RawMessage(`{"n":4}`)}, nil)
	do := func(fn, in string) string {
		out, err := s.Do(t.Context(), fn, json.RawMessage(in), nil)
		return string(out) + strings.SplitN(says(err), ":", 2)[0]
	}
	for _, step := range []struct{ fn, in, want, state string }{
		{"list", ``, "5", `{"n":5}`},
		{"list", `1`, "problem", `{"n":6}`}, // a token that it got on the way is still good
		{"list", `2`, "crash", `{"n":6}`},
		{"list", ``, "7", `{"n":7}`}, // a crash costs nobody what was kept before
		{"fetch", ``, "", `{"token":"t"}`},
		{"check", ``, `{"token":"t"}`, `{"token":"t"}`},
	} {
		if got := do(step.fn, step.in); got != step.want || string(s.State()) != step.state {
			t.Errorf("%s(%s): %s with %s, want %s with %s", step.fn, step.in, got, s.State(), step.want, step.state)
		}
	}
	p, _ = Compile(`exports.x={check(c){c.state=[1]},list(){},fetch(){}}`)
	if _, err := p.Open(api.Opening{Family: "secretStore", Kind: "x"}, nil).Do(t.Context(), "check", nil, nil); !strings.Contains(says(err), "state has to be an object") {
		t.Error(says(err))
	}
	// Every source of a kind would share it, so there's none.
	p, _ = Compile(`exports.x={parse(c){return[typeof c.state]}}`)
	s = p.Open(api.Opening{Family: "source", Kind: "x", State: json.RawMessage(`{"n":4}`)}, nil)
	if out, err := s.Do(t.Context(), "parse", nil, nil); string(out) != `["undefined"]` {
		t.Error(string(out), says(err))
	}
}

func TestAMessageArrivesAsItIs(t *testing.T) {
	p, _ := Compile(`exports.x={parse(_,m){return[m.headers.a,m.body]}}`)
	body := "a\r\n \u2028\x00 \U0001f600 \"\\"
	out, err := p.Open(api.Opening{Family: "source", Kind: "x"}, nil).Do(t.Context(), "parse", json.RawMessage(`{"headers":{"a":"b"}}`), []byte(body))
	var got []string
	if err != nil || json.Unmarshal(out, &got) != nil || !slices.Equal(got, []string{"b", body}) {
		t.Errorf("%q %s", got, says(err))
	}
}

func TestWhatItSays(t *testing.T) {
	_, s, _ := tool{}.run(t, `console.log("a",1,{b:[2]},undefined,null,()=>1);console.log(new Error("e"));console.log("ü".repeat(40000));console.log("never")`)
	said := s.Said()
	if !strings.HasPrefix(said, "a 1 {\"b\":[2]} undefined null ()=>1\nError: e") || len(said) > api.LogSize || len(said) < api.LogSize-2 || strings.Contains(said, "never") {
		t.Errorf("%d bytes: %.200q", len(said), said)
	}
	if out, err := s.Do(t.Context(), "check", nil, nil); err != nil || s.Said() != "" {
		t.Error(out, err, s.Said())
	}
}

// A mistake that ends the call can't be caught, and neither can the end of its time.
func TestNothingCatchesTheEnd(t *testing.T) {
	why := errors.New("over")
	for name, code := range map[string]string{
		"a loop":         `for(;;){try{for(;;);}catch{}finally{}}`,
		"a request":      `for(;;){try{fetch("x")}catch{}}`,
		"promises":       `const f=()=>Promise.resolve().then(f);await f()`,
		"while it loads": ``,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			start := ""
			if code == "" {
				start = "for(;;){try{for(;;);}catch{}};"
			}
			p, err := Compile(start + `exports.x={check(){},tools:{async t(){` + code + `},u(){return 1}}}`)
			if err != nil {
				t.Fatal(says(err))
			}
			s := p.Open(api.Opening{Family: "tools", Kind: "x", Tools: []string{"t", "u"}}, func(ctx context.Context, _ api.Ask, _ []byte) (api.Answer, []byte) {
				cancel(why)
				return api.Answer{Status: 200}, nil
			})
			time.AfterFunc(50*time.Millisecond, func() { cancel(why) })
			at := time.Now()
			if _, err := s.Do(ctx, "tools.t", nil, nil); !errors.Is(err, why) || time.Since(at) > 5*time.Second {
				t.Errorf("%v after %v", err, time.Since(at))
			}
			if start != "" {
				return
			}
			if out, err := s.Do(t.Context(), "tools.u", nil, nil); string(out) != "1" {
				t.Error("the next call: ", string(out), says(err))
			}
		})
	}
}

// A request that the end of the call cut off has no answer. The script doesn't go on with an empty one,
// which it could keep.
func TestNothingFollowsAnEndedRequest(t *testing.T) {
	p, err := Compile(`exports.x={check(){},list(){},fetch({state}){state.token=fetch("https://example.com").headers.get("token");return 1}}`)
	if err != nil {
		t.Fatal(says(err))
	}
	for range 300 {
		ctx, cancel := context.WithCancelCause(t.Context())
		why := errors.New("over")
		s := p.Open(api.Opening{Family: "secretStore", Kind: "x"}, func(context.Context, api.Ask, []byte) (api.Answer, []byte) {
			cancel(why)
			return api.Answer{}, nil
		})
		if out, err := s.Do(ctx, "fetch", nil, nil); !errors.Is(err, why) || s.State() != nil {
			t.Fatalf("%s %s, state %s", out, says(err), s.State())
		}
	}
}

func TestSignatures(t *testing.T) {
	r, _ := rsa.GenerateKey(rand.Reader, 2048)
	e, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	encoded := func(kind string, der []byte, _ error) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	pkcs8 := func(k any) string {
		der, err := x509.MarshalPKCS8PrivateKey(k)
		return encoded("PRIVATE KEY", der, err)
	}
	sec1, err := x509.MarshalECPrivateKey(e)
	digest := sha256.Sum256([]byte("data"))
	for name, c := range map[string]struct {
		alg, key string
		want     func([]byte) bool
	}{
		"RS256":         {"RS256", pkcs8(r), func(s []byte) bool { return rsa.VerifyPKCS1v15(&r.PublicKey, 5, digest[:], s) == nil }},
		"RS256, PKCS 1": {"RS256", encoded("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(r), nil), func(s []byte) bool { return rsa.VerifyPKCS1v15(&r.PublicKey, 5, digest[:], s) == nil }},
		"ES256": {"ES256", encoded("EC PRIVATE KEY", sec1, err), func(s []byte) bool {
			return len(s) == 64 && ecdsa.Verify(&e.PublicKey, digest[:], new(big.Int).SetBytes(s[:32]), new(big.Int).SetBytes(s[32:]))
		}},
		"the wrong kind":   {"RS256", pkcs8(e), nil},
		"another curve":    {"ES256", pkcs8(p384), nil},
		"not a key at all": {"ES256", encoded("PRIVATE KEY", []byte("a"), nil), nil},
	} {
		out, _, err := tool{Opening: api.Opening{Settings: map[string]any{"key": c.key}}}.run(t, `return crypto.sign("`+c.alg+`",settings.key,"data").toBase64()`)
		var text string
		_ = json.Unmarshal([]byte(out), &text)
		signature, _ := base64.StdEncoding.DecodeString(text)
		if c.want == nil && says(err) == "" || c.want != nil && !c.want(signature) {
			t.Errorf("%s: %s %s", name, out, says(err))
		}
	}
}

func TestATimeThatStandsStill(t *testing.T) {
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	out, _, err := tool{Opening: api.Opening{Now: at}}.run(t, `return[new Date().toISOString(),Date.now(),new Date(0).toISOString(),Date.parse("1970-01-01")]`)
	if out != `["2026-12-24T10:00:00.000Z",1798106400000,"1970-01-01T00:00:00.000Z",0]` {
		t.Error(out, says(err))
	}
}

// Importers and publish targets come later. What they need from the engine is here.
func TestRowsAndFiles(t *testing.T) {
	var asked []api.Ask
	o := tool{ask: answering(api.Answer{Status: 200}, `[[1,"a"]]`, &asked), Opening: api.Opening{Rows: true, File: true}}
	out, _, err := o.run(t, `return[rows("monitor",["id","name"],{after:3,limit:10}),fetch("x",{method:"PUT",body:file("a/b.html")}).status]`)
	if out != `[[[1,"a"]],200]` {
		t.Fatal(out, says(err))
	}
	if r := asked[0].Rows; r == nil || r.Table != "monitor" || !slices.Equal(r.Columns, []string{"id", "name"}) || r.After != 3 || r.Limit != 10 {
		t.Errorf("%+v", asked[0])
	}
	if h := asked[1].HTTP; h == nil || h.File != "a/b.html" || h.Method != "PUT" {
		t.Errorf("%+v", asked[1])
	}
	for code, want := range map[string]string{
		`rows("a",[])`:                            "a list of names",
		`rows("a",["b"],{limt:1})`:                `rows doesn't know "limt"`,
		`rows("a",["b"],{after:-1})`:              "a whole number",
		`try{rows("a",["b"],{limit:0})}catch{}`:   "a whole number",
		`try{file("")}catch{}`:                    "the path has to be text",
		`fetch("x",{body:String(file("a"))}).x.y`: "TypeError", // it's no text and shows nothing
		`crypto.hash("sha256",file("a"))`:         "has to be text or a Uint8Array",
	} {
		if _, _, err := o.run(t, code); !strings.Contains(says(err), want) {
			t.Errorf("%s: %s", code, says(err))
		}
	}
}

// The table for the reference and what the engine offers are the same.
func TestTheGlobalsAreTheOnesInTheReference(t *testing.T) {
	bare, _, err := tool{}.run(t, `const out=[];for(const n of Object.keys(globalThis))if(["crypto","console"].includes(n))for(const k of Object.keys(globalThis[n]))out.push(n+"."+k);else out.push(n);for(const n of ["fromHex","fromBase64"])if(typeof Uint8Array[n]==="function")out.push("Uint8Array."+n);return[out,Object.keys(globalThis)]`)
	if err != nil {
		t.Fatal(says(err))
	}
	var got [][]string
	_ = json.Unmarshal([]byte(bare), &got)
	want := map[string]bool{}
	for _, g := range api.Globals {
		want[g.Name] = true
	}
	for _, name := range got[0] {
		if !want[name] {
			t.Errorf("%s isn't in api.Globals", name)
		}
		delete(want, name)
	}
	if len(want) > 0 {
		t.Errorf("not offered: %v", want)
	}
	// The same for the members of what they give: what's there is described, and the other way round.
	members, _, err := tool{ask: answering(api.Answer{Status: 200}, "", nil), Opening: api.Opening{Rows: true}}.run(t, `const own=(o)=>{const p=Object.getPrototypeOf(o);return[...new Set([...Object.keys(o),...(p===Object.prototype?[]:Object.getOwnPropertyNames(p))])].filter(k=>!["constructor","name"].includes(k))};
		return{Response:own(fetch("x")),Problem:own(problem("a")).concat("message"),TextEncoder:own(new TextEncoder()),TextDecoder:own(new TextDecoder())}`)
	if err != nil {
		t.Fatal(says(err))
	}
	var has map[string][]string
	_ = json.Unmarshal([]byte(members), &has)
	for _, o := range api.Objects() {
		if has[o.Name] == nil {
			continue
		}
		var described []string
		for _, k := range o.Keys {
			if k.Name != "constructor" {
				described = append(described, k.Name)
			}
		}
		slices.Sort(described)
		slices.Sort(has[o.Name])
		if !slices.Equal(described, has[o.Name]) {
			t.Errorf("%s has %v, and the table says %v", o.Name, has[o.Name], described)
		}
		delete(has, o.Name)
	}
	if len(has) > 0 {
		t.Errorf("nothing describes %v", has)
	}
}

// What the two advisories and fuzzing found in the engine, on the pinned commit. The first two
// were a way out of the language.
func TestKnownHoles(t *testing.T) {
	for name, code := range map[string]string{
		"GHSA-943p-h5rg-xv8p": `let cur=new ArrayBuffer(64);const d=new Uint8Array(cur,8,4),z=new Uint8Array(4);z.constructor={[Symbol.species]:function(){return d}};z.map((_, i)=>{if(i===0)cur.transfer();return 0x41+i})`,
		"a detached body":     `const b=new Uint8Array(8);b.buffer.transfer();return crypto.hash("sha256",b).length`,
		"null prototype":      `const a=[1,2,3];Object.setPrototypeOf(a,null);[].shift.call(a)`,
		"empty set":           `new Uint8Array(0).set(new Uint8Array(0))`,
		"fromEntries":         `Object.fromEntries([[]])`,
		"toLocaleString":      `Object.prototype.toLocaleString.call(Object.create(null))`,
		"an invalid date":     `return new Date(NaN)`,
		"species":             `const d=new Float64Array(1),z=new Uint8Array(1024);z.constructor={[Symbol.species]:function(){return d}};z.map(()=>255);z.filter(()=>true)`,
	} {
		_, _, err := tool{}.run(t, code)
		if got := says(err); strings.Contains(got, "runtime error") || strings.Contains(got, "nil pointer") {
			t.Logf("%s: the engine stumbles and catches itself: %s", name, got)
		} else if strings.HasPrefix(got, "error: ") {
			t.Errorf("%s: %s", name, got)
		}
	}
}
