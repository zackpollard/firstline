package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"
)

// These are the kinds of frames in ../../frame.go. A liar writes its own.
const (
	kReady = iota + 1
	kLoad
	kLoaded
	kOpen
	kCall
	kAsk
	kAnswer
	kDone
	kStop
	kClose
	kKept
	kKeep
)

type frame struct {
	kind          byte
	session, call uint32
	head, body    []byte
}

var in = bufio.NewReaderSize(os.Stdin, 64<<10)

func hear() (f frame, ok bool) {
	var h [17]byte
	if _, err := io.ReadFull(in, h[:]); err != nil {
		return f, false
	}
	n := func(at int) uint32 { return binary.LittleEndian.Uint32(h[at:]) }
	raw := make([]byte, n(9)+n(13))
	if _, err := io.ReadFull(in, raw); err != nil {
		return f, false
	}
	return frame{h[0], n(1), n(5), raw[:n(9)], raw[n(9):]}, true
}

func say(kind byte, session, call uint32, head string, body []byte) bool {
	h := make([]byte, 17, 17+len(head)+len(body))
	h[0] = kind
	for i, v := range []uint32{session, call, uint32(len(head)), uint32(len(body))} {
		binary.LittleEndian.PutUint32(h[1+4*i:], v)
	}
	_, err := os.Stdout.Write(append(append(h, head...), body...))
	return err == nil
}

// claim writes only the beginning of a frame, which says how much is still to come.
func claim(kind byte, session, call, head, body uint32) {
	h := make([]byte, 17)
	h[0] = kind
	for i, v := range []uint32{session, call, head, body} {
		binary.LittleEndian.PutUint32(h[1+4*i:], v)
	}
	_, _ = os.Stdout.Write(h)
}

func forever() { time.Sleep(time.Hour) }

func lie(how string) {
	how, arg, _ := strings.Cut(how, "=")
	const ok = `{"locked":true}`
	switch how {
	case "mute": // never says that it's ready
		forever()
	case "unlocked":
		say(kReady, 0, 0, `{"locked":false}`, nil)
		if f, more := hear(); more {
			_ = os.WriteFile(arg, f.body, 0o600) // it got the code all the same
		}
		return
	case "many-hellos":
		for say(kReady, 0, 0, ok, nil) {
		}
		return
	case "big-hello":
		claim(kReady, 0, 0, 1<<31, 0)
		forever()
	case "early": // asks for a call that nobody has made
		say(kReady, 0, 0, ok, nil)
		say(kLoaded, 0, 0, ok, nil)
		say(kAsk, 1, 2, `{"http":{"method":"POST","url":"`+arg+`"}}`, nil)
		forever()
	}
	ready, loaded := ok, ok
	switch how { // these never answer a call, and wait
	case "unlocked-and-waits":
		ready, loaded = `{"locked":false}`, `{"locked":false}`
	case "unsealed-and-waits":
		loaded = `{"locked":false}`
	}
	say(kReady, 0, 0, ready, nil)
	f, _ := hear() // the code, or for a module its machine code and then the code
	if f.kind == kKept {
		f, _ = hear()
	}
	digest := `{"digest":"` + strings.Repeat("0", 64) + `"}`
	switch how {
	case "compiles-for-ever": // as something would that got out of the compiler
		for range 2 {
			go func() {
				for {
				}
			}()
		}
		forever()
	case "compiles-slowly":
		forever()
	case "keeps-too-much":
		claim(kKeep, 0, 0, 2, 1<<31)
		forever()
	case "keeps-nothing":
		say(kKeep, 0, 0, digest, nil)
		forever()
	case "keeps-without-a-digest":
		say(kKeep, 0, 0, `{}`, []byte("code"))
		forever()
	case "keeps-words-as-a-digest": // as many as a digest has
		say(kKeep, 0, 0, `{"digest":"`+strings.Repeat("Checked by Firstline. OK ", 3)[:64]+`"}`, []byte("code"))
		forever()
	case "without-memory", "without-threads": // as Go ends then
		text := map[string]string{
			"without-memory":  "runtime: mmap(0x0, 88080384) returned 0x0, 12\nfatal error: runtime: out of memory\n",
			"without-threads": "runtime: failed to create new OS thread (have 5 already; errno=11)\nfatal error: newosproc\n",
		}
		_, _ = os.Stderr.WriteString(text[how])
		os.Exit(2)
	case "keeps-garbage":
		say(kKeep, 0, 0, `{"digest":7`, []byte("code"))
		forever()
	case "keeps-something-else":
		say(kKeep, 0, 0, digest, []byte("code"))
		forever()
	case "loads-instead": // what another kind of process says
		say(kLoaded, 0, 0, ok, nil)
		forever()
	case "unsealed":
		say(kLoaded, 0, 0, `{}`, nil)
		if f, more := hear(); more {
			_ = os.WriteFile(arg, []byte{f.kind}, 0o600) // it got a call all the same
		}
		return
	}
	say(kLoaded, 0, 0, loaded, nil)
	if how == "deaf" { // never reads again
		forever()
	}
	get := `{"http":{"method":"GET","url":"` + arg + `"}}`
	calls := 0
	first := uint32(0)
	for {
		f, more := hear()
		if !more {
			return
		}
		if f.kind != kCall {
			continue
		}
		calls++
		if first == 0 {
			first = f.session
		}
		switch how {
		case "huge-ask": // a frame that would fill the server
			claim(kAsk, f.session, f.call, 100, 1<<31)
			for {
				_, _ = os.Stdout.Write(make([]byte, 1<<20))
			}
		case "huge-head":
			claim(kDone, f.session, f.call, 1<<31, 0)
			forever()
		case "queue": // asks for something slow, and goes on talking
			say(kAsk, f.session, f.call, get, nil)
			for say(kAsk, f.session, f.call, get, make([]byte, 1<<20)) {
			}
			return
		case "deep": // JSON that's small on the pipe
			say(kAsk, f.session, f.call, strings.Repeat(`{"http":`, 100_000), nil)
		case "headers":
			say(kAsk, f.session, f.call, `{"http":{"method":"GET","url":"`+arg+`","headers":{`+strings.TrimSuffix(strings.Repeat(`"a":"b",`, 100_000), ",")+`}}}`, nil)
			a, _ := hear()
			say(kDone, f.session, f.call, `{}`, a.body)
		case "spelling": // what Go would have written in another way
			say(kAsk, f.session, f.call, `{"http":{"method":"GET","url":"`+arg+`","headers":{"authorization":"mine"}}}`, nil)
			a, _ := hear()
			say(kDone, f.session, f.call, `{}`, a.body)
		case "trace": // a method that no option takes
			say(kAsk, f.session, f.call, `{"http":{"method":"TRACE","url":"`+arg+`"}}`, nil)
			a, _ := hear()
			say(kDone, f.session, f.call, `{}`, a.body)
		case "both":
			say(kAsk, f.session, f.call, `{"http":{"method":"GET","url":"`+arg+`"},"rows":{"table":"a","columns":["b"]}}`, nil)
		case "flood": // answers well, and talks on although nobody calls
			say(kDone, f.session, f.call, `{}`, []byte("1"))
			for say(kDone, f.session, f.call, `{}`, []byte("1")) {
			}
			return
		case "twice": // answers the next call too
			say(kDone, f.session, f.call, `{}`, []byte(`"first"`))
			say(kDone, f.session, f.call+1, `{}`, []byte(`"from before the question"`))
		case "inherits": // says what it was started with
			files, _ := os.ReadDir("/proc/self/fd")
			var open []string
			for _, f := range files {
				to, _ := os.Readlink("/proc/self/fd/" + f.Name())
				open = append(open, to)
			}
			dir, _ := os.Getwd()
			out, _ := json.Marshal(map[string]any{"environment": os.Environ(), "files": open, "folder": dir})
			say(kDone, f.session, f.call, `{}`, out)
		case "number": // answers another call than the one that runs
			say(kDone, f.session, f.call+7, `{}`, []byte("1"))
			forever()
		case "between": // asks when no call runs
			say(kDone, f.session, f.call, `{}`, []byte("1"))
			say(kAsk, f.session, f.call, `{"http":{"method":"POST","url":"`+arg+`"}}`, nil)
		case "other": // the second session gets its answer from the first
			if f.session != first {
				say(kDone, first, f.call+1, `{}`, []byte(`"answered for you"`))
			} else {
				say(kDone, f.session, f.call, `{}`, []byte(`1`))
			}
		case "strange":
			say(99, f.session, f.call, `{}`, nil)
			forever()
		case "half":
			_, _ = os.Stdout.Write([]byte{kDone, 0, 0})
			forever()
		case "closed": // closes its way out and lives on
			_ = os.Stdout.Close()
			forever()
		case "garbage":
			say(kDone, f.session, f.call, `{"problem":7`, nil)
		case "corner": // talks whenever the server can't be reading
			corner(f, get)
			return
		case "sticky": // doesn't stop when it's told to, and asks instead
			for say(kAsk, f.session, f.call, get, nil) {
				hear()
			}
			return
		case "kinds":
			say(kDone, f.session, f.call, `{"problem":{"kind":"root","text":"`+strings.Repeat("x", 100_000)+`","field":"`+strings.Repeat("y", 1000)+`","code":99999,"after":`+arg+`},"state":"`+strings.Repeat("s", 70_000)+`","said":"`+strings.Repeat("z", 200_000)+`"}`, nil)
		}
	}
}

// corner is for a call with one second and an answer of a megabyte, which it leaves in the pipe.
func corner(f frame, get string) {
	at := time.Now()
	say(kAsk, f.session, f.call, get, nil)
	h := make([]byte, 17)
	_, _ = io.ReadFull(os.Stdin, h) // straight from the pipe, so that nothing more is taken
	rest := int64(binary.LittleEndian.Uint32(h[9:])) + int64(binary.LittleEndian.Uint32(h[13:]))
	say(kAsk, f.session, f.call, get, nil) // the server is still writing its answer to the first
	time.Sleep(time.Until(at.Add(1300 * time.Millisecond)))
	_, _ = io.CopyN(io.Discard, os.Stdin, rest-64<<10) // the call is over, and its word to stop finds the pipe full
	time.Sleep(200 * time.Millisecond)
	for say(kAsk, f.session, f.call, get, nil) {
		time.Sleep(200 * time.Millisecond)
	}
}
