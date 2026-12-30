package module

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/zackpollard/firstline/internal/plugin/api"
	made "github.com/zackpollard/firstline/internal/plugin/module/moduletest"
)

// load compiles a module and gets it ready with what came of that, as two processes would.
func load(t testing.TB, file []byte) *Program {
	t.Helper()
	machine, err := Compile(file)
	if err != nil {
		t.Fatal(why(err))
	}
	p, err := Load(file, machine)
	if err != nil {
		t.Fatal(why(err))
	}
	return p
}

// why is an error as the plugin's page shows it.
func why(err error) string {
	if c, ok := errors.AsType[*api.Crash](err); ok {
		return "crash: " + c.Text
	}
	if p, ok := errors.AsType[*api.Problem](err); ok {
		return p.Kind + ": " + p.Text
	}
	return fmt.Sprint(err)
}

func store(p *Program, ask Ask) *Session {
	return p.Open(api.Opening{Family: "secretStore", Kind: "x"}, ask)
}

func nobody(context.Context, api.Ask, []byte) (api.Answer, []byte) { return api.Answer{}, nil }

var seven = [2]string{`{"op":"done"}`, "7"}

// A module that needs what this Firstline doesn't have is refused at the install, and not at every call.
func TestImports(t *testing.T) {
	wants := func(from, name string, shape byte) made.Module {
		return made.Module{Imports: [][]byte{made.Function(from, name, shape)}}
	}
	other := func(b ...byte) made.Module {
		return made.Module{Imports: [][]byte{append([]byte("\x03env\x01x"), b...)}}
	}
	for what, c := range map[string]struct {
		file made.Module
		says string
	}{
		"nothing more":        {made.Module{}, ""},
		"what's there":        {wants("firstline_1", "take", made.Take), ""},
		"WASI's":              {wants("wasi_snapshot_preview1", "fd_write", made.Four), ""},
		"something newer":     {wants("firstline_1", "rows", made.Call), "firstline_1.rows, which this Firstline doesn't have. A newer one may"},
		"another format":      {wants("firstline_2", "call", made.Call), "firstline_2.call, which Firstline doesn't have"},
		"another shape":       {wants("firstline_1", "take", made.Call), "takes firstline_1.take for something else"},
		"WASI's in new shape": {wants("wasi_snapshot_preview1", "fd_write", made.Take), "takes wasi_snapshot_preview1.fd_write for something else"},
		"a socket":            {wants("wasi_snapshot_preview1", "sock_open", made.Four), "sock_open, which Firstline doesn't have"},
		"JavaScript's":        {wants("env", "abort", made.Empty), "env.abort, which Firstline doesn't have"},
		"a table":             {other(1, 0x70, 0, 1), "a memory, a table or a variable"},
		"a variable":          {other(3, 0x7f, 0), "a memory, a table or a variable"},
		"a program":           {made.Module{Also: []string{"_start"}}, "-buildmode=c-shared"},
		"a library":           {made.Module{Also: []string{"_start"}, First: []byte{}}, ""},
		"tail calls":          {made.Module{Then: slices.Concat(made.Const(0), made.Const(0), []byte{0x12, 1})}, "tail-call"},
	} {
		_, err := Compile(c.file.Bytes())
		if said := why(err); (err != nil) != (c.says != "") || !strings.Contains(said, c.says) {
			t.Errorf("%s: %s", what, said)
		}
	}
}

// A module that lacks something is refused as well.
func TestExports(t *testing.T) {
	good := made.Module{}.Bytes()
	for from, to := range map[string]struct{ now, says string }{
		"\x09firstline": {"\x09firstlime", "doesn't export firstline(i32, i32)"},
		"\x06memory":    {"\x06memori", "doesn't export its memory"},
		// The function that begins a call gets the shape of one that takes nothing.
		"\x03\x04\x03\x01\x02\x02": {"\x03\x04\x03\x02\x02\x02", "doesn't export firstline(i32, i32)"},
	} {
		bad := bytes.Replace(good, []byte(from), []byte(to.now), 1)
		if bytes.Equal(bad, good) {
			t.Fatalf("%q isn't there", from)
		}
		if _, err := Compile(bad); err == nil || !strings.Contains(why(err), to.says) {
			t.Errorf("%q: %s", to.now, why(err))
		}
	}
	for _, bad := range [][]byte{nil, {0}, []byte("\x00asm"), good[:len(good)-3], []byte("exports.x = {}")} {
		if _, err := Compile(bad); err == nil || !strings.HasPrefix(why(err), "crash: ") {
			t.Errorf("%q: %s", bad, why(err))
		}
	}
}

// What a module says is read as strictly as what a script does. Whatever gets through here has to get
// through for ever.
func TestStrict(t *testing.T) {
	const at = `"url":"https://store.example.com/"`
	say := func(all ...string) (out [][2]string) {
		for _, s := range all {
			out = append(out, [2]string{s})
		}
		return append(out, seven)
	}
	get := func(more string) [][2]string { return say(`{"op":"http","method":"GET",` + at + more + `}`) }
	done := func(more, answer string) [][2]string { return [][2]string{{`{"op":"done",` + more + `}`, answer}} }
	problem := func(s string) [][2]string { return done(`"problem":{`+s+`}`, "") }
	for what, c := range map[string]struct {
		says  [][2]string
		comes string // or 7
	}{
		"an answer":                  {say(), ""},
		"nothing":                    {[][2]string{{`{"op":"done"}`}}, "nothing"},
		"null":                       {[][2]string{{`{"op":"done"}`, "null"}}, "null"},
		"a line":                     {say(`{"op":"log","text":"x"}`), ""},
		"a request":                  {get(`,"headers":{"A":"b"},"delivers":"status"`), ""},
		"a yes in JSON":              {get(`,"delivers":{"json":{"ok":true,"result":{"n":null}}}`), ""},
		"space":                      {say(` { "op" : "log" , "text" : "x" } `), ""},
		"an answer that isn't there": {[][2]string{}, "crash: x ended without an answer"},
		"a problem":                  {problem(`"text":"x"`), "other: x"},
		"a whole problem":            {problem(`"kind":"status","text":"x","code":429,"after":3`), "status: x"},
		"a problem with a state":     {done(`"problem":{"text":"x"},"state":{}`, ""), "other: x"},
		"a setting that's wrong":     {problem(`"kind":"invalid","text":"x","field":"key"`), "invalid: x"},
		"what Firstline said":        {problem(`"kind":"timeout","text":"x","ours":true`), "timeout: x"},
		"a crash":                    {done(`"crash":"mine"`, ""), "crash: mine"},
		"an empty crash":             {done(`"crash":""`, ""), "crash: "},

		"capitals":                {say(`{"OP":"log","TEXT":"x"}`), `nothing knows "OP"`},
		"a key in capitals":       {say(`{"op":"log","Text":"x"}`), `nothing knows "Text"`},
		"a key twice":             {say(`{"op":"log","text":"a","text":"b"}`), `"text" is there twice`},
		"op twice":                {say(`{"op":"log","op":"log","text":"b"}`), `"op" is there twice`},
		"a header twice":          {get(`,"headers":{"A":"b","A":"c"}`), `headers: "A" is there twice`},
		"a header that's null":    {get(`,"headers":{"A":null}`), `headers: "A" has to be text`},
		"more behind it":          {say(`{"op":"log","text":"x"} {`), "something follows"},
		"another behind it":       {say(`{"op":"log","text":"x"}{}`), "something follows"},
		"a key of another op":     {done(`"url":"x"`, "7"), `nothing knows "url"`},
		"a new option":            {get(`,"file":"x"`), `nothing knows "file"`},
		"null for left out":       {get(`,"delivers":null`), "delivers is null"},
		"a number as text":        {say(`{"op":"log","text":7}`), "text: it has the wrong type"},
		"a line with a body":      {[][2]string{{`{"op":"log","text":"x"}`, "y"}, seven}, "has no body"},
		"a new op":                {say(`{"op":"rows"}`), `doesn't know what "rows" is`},
		"no op":                   {say(`{}`), `doesn't know what "" is`},
		"no JSON":                 {say(`op=done`), `doesn't know what "" is`},
		"a list":                  {say(`[]`), `doesn't know what "" is`},
		"bytes in a line":         {say("{\"op\":\"log\",\"text\":\"a\xff\"}"), "UTF-8"},
		"bytes in the answer":     {[][2]string{{`{"op":"done"}`, "\"a\xff\xfe\""}}, "UTF-8"},
		"a line without its text": {say(`{"op":"log"}`), "text is missing"},
		"nothing to ask":          {say(`{"op":"http"}`), "method, url is missing"},
		"no address":              {say(`{"op":"http","method":"GET"}`), "url is missing"},
		"no text":                 {problem(`"kind":"other"`), "text is missing"},
		"an empty text":           {problem(`"text":""`), "needs a text"},
		"an empty problem":        {problem(``), "text is missing"},
		"an unknown kind":         {problem(`"kind":"zzz","text":"x"`), `the kind of problem "zzz"`},
		"an empty kind":           {problem(`"kind":"","text":"x"`), `the kind of problem ""`},
		"Firstline's own kind":    {problem(`"kind":"timeout","text":"x"`), `the kind of problem "timeout"`},
		"status without code":     {problem(`"kind":"status","text":"x"`), "status and code"},
		"code without status":     {problem(`"text":"x","code":404`), "status and code"},
		"a code that's none":      {problem(`"kind":"status","text":"x","code":7`), "a status such as 429"},
		"a code of 0":             {problem(`"kind":"status","text":"x","code":0`), "a status such as 429"},
		"invalid without field":   {problem(`"kind":"invalid","text":"x"`), "invalid and field"},
		"field without invalid":   {problem(`"field":"key","text":"x"`), "invalid and field"},
		"an empty field":          {problem(`"kind":"invalid","field":"","text":"x"`), "invalid and field"},
		"after in the past":       {problem(`"kind":"status","text":"x","code":429,"after":-5`), "a number of seconds"},
		"after without status":    {problem(`"text":"x","after":5`), "a number of seconds"},
		"after without end":       {problem(`"kind":"status","text":"x","code":429,"after":1e40`), "after: it has the wrong type"},
		"half a second":           {problem(`"kind":"status","text":"x","code":429,"after":0.5`), "after: it has the wrong type"},
		"a problem and a crash":   {done(`"problem":{"text":"x"},"crash":"y"`, ""), "beside a crash"},
		"a state and a crash":     {done(`"state":{},"crash":"y"`, ""), "beside a crash"},
		"an answer and a crash":   {done(`"crash":"y"`, "7"), "beside a crash"},
		"a problem and an answer": {done(`"problem":{"text":"x"}`, "7"), "not with both"},
		"a state that's a list":   {done(`"state":[]`, "7"), "state has to be an object"},
		"a large state":           {done(`"state":{"a":"`+strings.Repeat("a", api.StateSize)+`"}`, "7"), "up to 64 KB"},
		"two ends":                {[][2]string{seven, seven}, "went on after"},
		"a line after the end":    {[][2]string{seven, {`{"op":"log","text":"x"}`}}, "went on after"},

		"a yes that's a word":   {get(`,"delivers":"ok"`), "what a yes looks like"},
		"a yes that's empty":    {get(`,"delivers":{"json":{}}`), "what a yes looks like"},
		"a yes that's nothing":  {get(`,"delivers":{}`), "what a yes looks like"},
		"a yes with a list":     {get(`,"delivers":{"json":{"a":[]}}`), "what a yes looks like"},
		"a yes with more":       {get(`,"delivers":{"json":{"a":1},"b":1}`), "what a yes looks like"},
		"a yes twice":           {get(`,"delivers":{"json":{"a":1,"a":2}}`), "what a yes looks like"},
		"a yes that's too long": {get(`,"delivers":{"json":{"a":"` + strings.Repeat("a", 4<<10) + `"}}`), "delivers has more than 4 KB"},
		"long headers":          {get(`,"headers":{"A":"` + strings.Repeat("a", 64<<10) + `"}`), "more than 64 KB"},
		"a large body":          {[][2]string{{`{"op":"http","method":"PUT",` + at + `}`, strings.Repeat("a", 2<<20+1)}, seven}, "more than 2 MB"},
		"a large answer":        {[][2]string{{`{"op":"done"}`, `"` + strings.Repeat("a", 2<<20) + `"`}}, "returned more than 2 MB"},
		"a huge head":           {say(`{"op":"log","text":"` + strings.Repeat("a", 1<<20) + `"}`), `a head with more than 1 MB. It begins with "{\"op\":\"log\"`},
	} {
		asked := 0
		s := store(load(t, made.Module{Says: c.says}.Bytes()), func(_ context.Context, a api.Ask, _ []byte) (api.Answer, []byte) {
			asked++
			return api.Answer{Status: 200}, []byte("fine")
		})
		out, err := s.Do(t.Context(), "x", nil, nil)
		got := string(out)
		switch {
		case err != nil:
			got = why(err)
		case out == nil:
			got = "nothing"
		}
		if c.comes == "" && got != "7" || !strings.Contains(got, c.comes) {
			t.Errorf("%s: %.300s", what, got)
		}
		if (asked == 1) != (what == "a request" || what == "a yes in JSON") {
			t.Errorf("%s: asked %d times", what, asked)
		}
	}
}

// Whatever a module does wrong, its page says what. A line that the author printed doesn't hide it.
func TestCrashes(t *testing.T) {
	exit := made.Function("wasi_snapshot_preview1", "proc_exit", made.Exit)
	print := made.Function("wasi_snapshot_preview1", "fd_write", made.Four)
	beyond := []byte{0x41, 0x7f, 0x28, 0x02, 0x00, 0x1a} // reads behind the end of its memory
	line := func(s string, then ...byte) made.Module {
		// Says is only there to have the text in memory, behind a place and a length.
		at := binary.LittleEndian.AppendUint32(nil, made.Heads+8)
		at = binary.LittleEndian.AppendUint32(at, uint32(len(s)))
		return made.Module{Imports: [][]byte{print, exit}, Data: string(at) + s, Then: slices.Concat(made.Run(2, 2, made.Heads, 1, 0), made.Drop, then)}
	}
	for what, c := range map[string]struct {
		file made.Module
		says string
	}{
		"traps":            {made.Module{Then: made.Trap}, "unreachable"},
		"traps too early":  {made.Module{First: made.Trap}, "unreachable"},
		"exits":            {made.Module{Imports: [][]byte{exit}, Then: made.Run(2, 3)}, "crash: it ended itself with code 3"},
		"exits with 0":     {made.Module{Imports: [][]byte{exit}, Then: made.Run(2, 0), Says: [][2]string{seven}}, "crash: it ended itself with code 0"},
		"a place outside":  {made.Module{Then: append(made.Run(0, -8, 4, 0, 0), 0x1a)}, "a place outside of its memory"},
		"a far place":      {made.Module{Then: append(made.Run(0, 0, -1, 0, 0), 0x1a)}, "a place outside of its memory"},
		"asks too early":   {made.Module{First: append(made.Run(0, 0, 0, 0, 0), 0x1a), Says: [][2]string{seven}}, "while it was being loaded"},
		"wants the world":  {made.Module{Pages: 65536}, "memory"},
		"says why":         {line("panicked at lib.rs", made.Trap...), "crash: panicked at lib.rs\n\nwasm error: unreachable"},
		"says why in Go":   {line("panic: everything is over", made.Run(3, 2)...), "crash: panic: everything is over\n\nit ended itself with code 2"},
		"says a lot":       {line("panic: "+strings.Repeat("a", 9000)+" goodbye", made.Trap...), "a goodbye\n\nwasm error: unreachable"},
		"prints, and more": {line("asking for the door\n", beyond...), "crash: wasm error: out of bounds memory access\n\nIt printed:\nasking for the door"},
		"prints, and ends": {line("asking for the door\n", made.Run(3, 3)...), "crash: it ended itself with code 3\n\nIt printed:\nasking for the door"},
	} {
		p, err := Compile(c.file.Bytes())
		if err == nil {
			var out api.Raw
			ready, _ := Load(c.file.Bytes(), p)
			out, err = store(ready, nobody).Do(t.Context(), "x", nil, nil)
			if out != nil {
				t.Errorf("%s: %s", what, out)
			}
		}
		if text := why(err); !strings.HasPrefix(text, "crash: ") || !strings.Contains(text, c.says) || len(text) > 5000 {
			t.Errorf("%s: %.300s", what, text)
		}
	}
	// What it says itself is better still.
	const says = `{"op":"done","crash":"mine"}`
	at := binary.LittleEndian.AppendUint32(nil, made.Heads)
	at = binary.LittleEndian.AppendUint32(at, 5)
	both := made.Module{Imports: [][]byte{print}, Data: says + string(at), Then: slices.Concat(
		made.Run(2, 2, made.Heads+int32(len(says)), 1, 0), made.Drop, made.Run(0, made.Heads, int32(len(says)), 0, 0), made.Drop)}
	s := store(load(t, both.Bytes()), nobody)
	if _, err := s.Do(t.Context(), "x", nil, nil); why(err) != "crash: mine" || s.Said() != says[:5] {
		t.Errorf("%s, and it printed %q", why(err), s.Said())
	}
	s = store(load(t, line("only here").Bytes()), nobody)
	_, _ = s.Do(t.Context(), "x", nil, nil)
	if s.Said() != "only here" {
		t.Errorf("%q", s.Said())
	}
}

// Every call finds the memory as the file has it. Only state is there again.
func TestAfresh(t *testing.T) {
	// It adds 1 to the last digit of its own answer, and says it.
	const at = made.Heads + len(`{"op":"done"}`)
	add := slices.Concat(made.Const(int32(at)), made.Const(int32(at)), []byte{0x2d, 0, 0}, made.Const(1), []byte{0x6a, 0x3a, 0, 0})
	file := made.Module{First: add, Says: [][2]string{seven}}.Bytes()
	s := store(load(t, file), nobody)
	for range 3 {
		if out, err := s.Do(t.Context(), "x", nil, nil); err != nil || string(out) != "8" {
			t.Fatalf("%s %s", out, why(err))
		}
	}
}

func TestState(t *testing.T) {
	keeps := load(t, made.Module{Says: [][2]string{{`{"op":"done","state":{"n":1}}`}}}.Bytes())
	s := store(keeps, nobody)
	if _, err := s.Do(t.Context(), "x", nil, nil); err != nil || string(s.State()) != `{"n":1}` {
		t.Errorf("%s %s", s.State(), why(err))
	}
	// Without a new one the old one stays.
	leaves := load(t, made.Module{Says: [][2]string{seven}}.Bytes())
	s = leaves.Open(api.Opening{Family: "secretStore", State: json.RawMessage(`{"n":2}`)}, nobody)
	if _, err := s.Do(t.Context(), "x", nil, nil); err != nil || string(s.State()) != `{"n":2}` {
		t.Errorf("%s %s", s.State(), why(err))
	}
	// A source has none, whoever offers it one.
	s = keeps.Open(api.Opening{Family: "source", State: json.RawMessage(`{"n":2}`)}, nobody)
	if _, err := s.Do(t.Context(), "x", nil, nil); err == nil || !strings.Contains(why(err), "has no state") || s.State() != nil {
		t.Errorf("%s %s", s.State(), why(err))
	}
}

// When a call is over nothing more happens for it, wherever the code is.
func TestOver(t *testing.T) {
	gone := errors.New("the time is over")
	get := [2]string{`{"op":"http","method":"GET","url":"https://store.example.com/"}`}
	asked := 0
	p := load(t, made.Module{Says: [][2]string{get, get, seven}}.Bytes())
	ctx, cancel := context.WithCancelCause(t.Context())
	s := store(p, func(context.Context, api.Ask, []byte) (api.Answer, []byte) {
		asked++
		cancel(gone)
		return api.Answer{}, nil
	})
	if out, err := s.Do(ctx, "x", nil, nil); !errors.Is(err, gone) || out != nil || asked != 1 {
		t.Error(string(out), err, asked)
	}

	// An hour's sleep, as WASI has it: a clock, how long, and how exactly.
	poll := binary.LittleEndian.AppendUint64(make([]byte, 16), 0)
	poll[16] = 1
	poll = binary.LittleEndian.AppendUint64(poll, uint64(time.Hour))
	poll = append(poll, make([]byte, 16)...)
	sleeps := made.Module{Imports: [][]byte{made.Function("wasi_snapshot_preview1", "poll_oneoff", made.Four)}, Data: string(poll), Then: append(made.Run(2, made.Heads, 0, 1, 512), 0x1a)}
	ctx, cancel = context.WithCancelCause(t.Context())
	at := time.Now()
	time.AfterFunc(20*time.Millisecond, func() { cancel(gone) })
	if _, err := store(load(t, sleeps.Bytes()), nobody).Do(ctx, "x", nil, nil); !errors.Is(err, gone) || time.Since(at) < 20*time.Millisecond || time.Since(at) > time.Minute {
		t.Error(why(err), time.Since(at))
	}
}

// A log ends where it's full, and that ends no call.
func TestLog(t *testing.T) {
	line := [2]string{`{"op":"log","text":"` + strings.Repeat("ü", 20<<10) + `"}`}
	s := store(load(t, made.Module{Says: [][2]string{line, line, line, seven}}.Bytes()), nobody)
	if out, err := s.Do(t.Context(), "x", nil, nil); err != nil || string(out) != "7" {
		t.Error(why(err))
	}
	if n := len(s.Said()); n > api.LogSize || n < api.LogSize-2 || strings.Contains(s.Said(), "\uFFFD") {
		t.Error(n)
	}
}

// The server never unpacks a file, and here one can't be larger than it says.
func TestUnpack(t *testing.T) {
	file := made.Module{}.Bytes()
	packed := made.Pack(file)
	if out, err := Unpack(packed); err != nil || !bytes.Equal(out, file) {
		t.Error(err)
	}
	lies := func(size uint32) []byte {
		b := bytes.Clone(packed)
		binary.LittleEndian.PutUint32(b[len(b)-4:], size)
		return b
	}
	bomb := made.Pack(make([]byte, 50<<20))
	small := bytes.Clone(bomb)
	binary.LittleEndian.PutUint32(small[len(small)-4:], 100)
	var stored bytes.Buffer
	w, _ := gzip.NewWriterLevel(&stored, gzip.NoCompression)
	_, _ = w.Write(make([]byte, api.ModuleSize+1))
	_ = w.Close()
	for what, c := range map[string]struct {
		packed []byte
		says   string
	}{
		"not packed":       {file, "packed with gzip"},
		"nothing":          {nil, "packed with gzip"},
		"cut":              {packed[:len(packed)-9], "crash: "},
		"claims less":      {lies(3), "damaged"},
		"claims more":      {lies(uint32(len(file) + 1)), "damaged"},
		"claims the world": {lies(1<<32 - 1), "up to 20 MB"},
		"more behind":      {append(bytes.Clone(packed), "more"...), "MB"},
		"two files":        {append(bytes.Clone(packed), packed...), "damaged"},
		"a bomb":           {bomb, "up to 20 MB"},
		"a bomb that lies": {small, "damaged"},
		"1 byte too much":  {stored.Bytes(), "up to 20 MB"},
	} {
		if out, err := Unpack(c.packed); err == nil || !strings.Contains(why(err), c.says) {
			t.Errorf("%s: %d bytes, %s", what, len(out), why(err))
		}
	}
}

// Machine code from another process is used, and nothing else is: not another module's, not a changed
// one, not half of one. This also holds on to the name of the field in the engine that kept.go fills: if
// an update moves that, every line here fails.
func TestKept(t *testing.T) {
	a, b := made.Module{Says: [][2]string{seven}}.Bytes(), made.Module{Says: [][2]string{seven, seven}}.Bytes()
	machine, err := Compile(a)
	if err != nil || len(machine) == 0 {
		t.Fatal("there's nothing to keep:", err)
	}
	if out, err := store(load(t, a), nobody).Do(t.Context(), "x", nil, nil); err != nil || string(out) != "7" {
		t.Fatal(string(out), err)
	}
	refuse := func(what string, file, machine []byte) {
		t.Helper()
		if _, err := Load(file, machine); !errors.Is(err, ErrNotKept) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// Whoever was given some makes none. That would need more memory and time than such a process has.
	if _, _, err := (&kept{have: machine}).Get([32]byte{}); !errors.Is(err, ErrNotKept) {
		t.Errorf("without its own it says %v", err)
	}
	refuse("nothing", a, nil)
	refuse("another module's", b, machine)
	refuse("half of it", a, machine[:len(machine)/2])
	refuse("more than it", a, append(bytes.Clone(machine), 0))
	code := func(machine []byte) string {
		r, _ := zstd.NewReader(nil)
		defer r.Close()
		out, err := r.DecodeAll(machine[32:], nil)
		return fmt.Sprintf("%x %v", out, err)
	}
	for at := range machine {
		broken := bytes.Clone(machine)
		broken[at] ^= 1
		if at < 32 || code(broken) != code(machine) { // some of the packing has no meaning
			refuse(fmt.Sprint("with a change at ", at), a, broken)
		}
	}
}

// Garbage is collected when nobody calculates, and calls wait for that.
func TestQuiet(t *testing.T) {
	// As Share leaves it. Otherwise Go collects by itself in between, and there's nothing left to do.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	runtime.GC()
	q := &quiet{live: heap()}
	q.begin()
	q.begin()
	waste := make([]byte, 2*garbage)
	waste[0] = 1
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	q.end()
	runtime.ReadMemStats(&after)
	if after.NumForcedGC != before.NumForcedGC {
		t.Error("somebody still calculates")
	}
	q.end()
	for range 1000 {
		if runtime.ReadMemStats(&after); after.NumForcedGC > before.NumForcedGC {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Error("nothing was collected")
}

// The clock is the server's, if it says what time it is.
func TestNow(t *testing.T) {
	clock := made.Function("wasi_snapshot_preview1", "clock_time_get", made.Clock)
	// The time goes where the answer is, as 8 bytes that UTF-8 lets through.
	head := `{"op":"done"}`
	at := int32(made.Heads + len(head))
	now := time.Unix(0, 0x1716151413121110)
	then := slices.Concat(made.Const(0), []byte{0x42, 0}, made.Const(at), []byte{0x10, 2, 0x1a}, made.Run(0, made.Heads, int32(len(head)), at, 8), made.Drop)
	p := load(t, made.Module{Imports: [][]byte{clock}, Data: head + "\x00\x00\x00\x00\x00\x00\x00\x00", Then: then}.Bytes())
	out, err := p.Open(api.Opening{Family: "secretStore", Now: now}, nobody).Do(t.Context(), "x", nil, nil)
	if err != nil || string(out) != "\x10\x11\x12\x13\x14\x15\x16\x17" {
		t.Errorf("%q %s", out, why(err))
	}
}
