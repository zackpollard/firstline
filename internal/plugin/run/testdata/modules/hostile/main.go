// Command hostile is a module with everything that one in Go can do to be a nuisance, and a few things
// that are fine. The tests pick one.
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"example.com/modules/kit"
)

func main() {}

func init() {
	kit.Run = func(c *kit.Call) (any, map[string]any) {
		if f := all[strings.TrimPrefix(c.Fn, "tools.")]; f != nil {
			return f(c)
		}
		return nil, map[string]any{"crash": "there's no " + c.Fn}
	}
}

func deep(n int) int { var room [64]int; room[n%64] = deep(n+1) + 1; return room[(n+1)%64] + deep(n) }

func at(n uint32) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&n)) }

func calculate(d time.Duration) {
	for until := time.Now().Add(d); time.Now().Before(until); {
	}
}

// bytes is memory that's in use, and not only promised.
func bytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = 1
	}
	return b
}

var kept [][]byte

var all = map[string]func(*kit.Call) (any, map[string]any){
	// These are fine.
	"good":  func(*kit.Call) (any, map[string]any) { return 7, nil },
	"check": func(*kit.Call) (any, map[string]any) { return nil, nil },
	"echo": func(c *kit.Call) (any, map[string]any) {
		return map[string]any{"kind": c.Kind, "settings": c.Settings, "unread": c.Unread, "in": c.In, "body": string(c.Body)}, nil
	},
	"counts": func(c *kit.Call) (any, map[string]any) {
		var state struct{ N int }
		if c.State != nil {
			_ = json.Unmarshal(c.State, &state)
		}
		return state.N, map[string]any{"state": map[string]int{"N": state.N + 1}}
	},
	"says no": func(*kit.Call) (any, map[string]any) {
		return nil, map[string]any{"problem": map[string]any{"kind": "refused", "text": "no"}, "state": map[string]int{"N": 40}}
	},
	"asks": func(c *kit.Call) (any, map[string]any) {
		var url string
		_ = json.Unmarshal(c.In, &url)
		a := kit.Fetch("GET", url, map[string]string{"X-Test": "yes"}, nil)
		return map[string]any{"status": a.Status, "cookies": a.Cookies, "body": string(a.Body), "problem": a.Problem}, nil
	},
	"changes": func(c *kit.Call) (any, map[string]any) {
		var url string
		_ = json.Unmarshal(c.In, &url)
		kit.Fetch("POST", url, nil, nil)
		calculate(time.Hour)
		return nil, nil
	},
	"hungry": func(*kit.Call) (any, map[string]any) {
		b := bytes(40 << 20)
		time.Sleep(20 * time.Millisecond)
		return len(b), nil
	},
	"naps": func(*kit.Call) (any, map[string]any) { time.Sleep(2600 * time.Millisecond); return 7, nil },
	"works": func(c *kit.Call) (any, map[string]any) { // nearly two seconds, and again after a request
		var url string
		_ = json.Unmarshal(c.In, &url)
		for range 3 {
			calculate(1200 * time.Millisecond)
			kit.Fetch("GET", url, nil, nil)
		}
		return 7, nil
	},
	"large": func(*kit.Call) (any, map[string]any) { return strings.Repeat("x", 2<<20-2), nil },

	// And these aren't.
	"a loop": func(*kit.Call) (any, map[string]any) {
		for {
		}
	},
	"all memory": func(*kit.Call) (any, map[string]any) {
		for {
			kept = append(kept, bytes(1e6))
		}
	},
	"a string that doubles": func(*kit.Call) (any, map[string]any) {
		for s := "x"; ; {
			s += s
		}
	},
	"a buffer beyond the limit": func(*kit.Call) (any, map[string]any) { return len(make([]byte, 3e9)), nil },
	"calling itself":            func(*kit.Call) (any, map[string]any) { return deep(0), nil },
	"collecting garbage": func(*kit.Call) (any, map[string]any) {
		for {
			runtime.GC()
		}
	},
	"a thousand goroutines": func(*kit.Call) (any, map[string]any) {
		for range 1000 {
			go func() {
				for {
					runtime.Gosched()
				}
			}()
		}
		for {
			runtime.Gosched()
		}
	},
	"a large answer": func(*kit.Call) (any, map[string]any) { return strings.Repeat("x", 20e6), nil },
	"a large crash":  func(*kit.Call) (any, map[string]any) { panic(strings.Repeat("x", 20e6)) },
	"a flood of lines": func(*kit.Call) (any, map[string]any) {
		for line := strings.Repeat("\x01", 1e5); ; {
			kit.Say(map[string]any{"op": "log", "text": line}, nil)
		}
	},
	"a flood of output": func(*kit.Call) (any, map[string]any) {
		for line := strings.Repeat("\x01", 1e5); ; {
			fmt.Fprint(os.Stderr, line)
		}
	},
	"an hour of sleep": func(*kit.Call) (any, map[string]any) { time.Sleep(time.Hour); return nil, nil },
	"a deadlock":       func(*kit.Call) (any, map[string]any) { select {} },
	"an exit":          func(*kit.Call) (any, map[string]any) { os.Exit(0); return nil, nil },
	"a panic":          func(*kit.Call) (any, map[string]any) { panic("on purpose") },
	"asking for ever": func(*kit.Call) (any, map[string]any) {
		for {
			kit.Fetch("GET", "https://elsewhere.example/", nil, nil)
		}
	},
	"a wild pointer":     func(*kit.Call) (any, map[string]any) { return *(*byte)(at(0xfffffff0)), nil },
	"words from nowhere": func(*kit.Call) (any, map[string]any) { return kit.Raw(at(0xfffffff0), 1000, nil, 0), nil },
	"words without end":  func(*kit.Call) (any, map[string]any) { return kit.Raw(nil, 0xffffffff, nil, 0xffffffff), nil },
	"an answer to nowhere": func(*kit.Call) (any, map[string]any) {
		head := []byte(`{"op":"http","method":"GET","url":"https://elsewhere.example/"}`)
		kit.Raw(unsafe.Pointer(&head[0]), uint32(len(head)), nil, 0)
		kit.Take(at(0xffffff00), at(0xffffff00))
		return nil, nil
	},
	"half a sentence": func(*kit.Call) (any, map[string]any) {
		head := []byte(`{"op":[`)
		return kit.Raw(unsafe.Pointer(&head[0]), uint32(len(head)), nil, 0), nil
	},
	"two ends": func(*kit.Call) (any, map[string]any) {
		kit.Say(map[string]any{"op": "done"}, nil)
		return 7, nil
	},

	"looks around": func(*kit.Call) (any, map[string]any) {
		out := map[string]string{}
		try := func(what string, err error) { out[what] = fmt.Sprint(err) }
		_, err := os.ReadFile("/etc/passwd")
		try("a file", err)
		try("writing", os.WriteFile("x", nil, 0o600))
		_, err = os.ReadDir("/")
		try("a folder", err)
		_, err = net.DialTimeout("tcp", "127.0.0.1:1", time.Second)
		try("a connection", err)
		_, err = net.LookupHost("example.com")
		try("a name", err)
		try("a program", exec.Command("sh").Run())
		out["the environment"] = fmt.Sprint(len(os.Environ()), len(os.Args))
		return out, nil
	},
}
