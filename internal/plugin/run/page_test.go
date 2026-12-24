package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// These tests send pages as paging will: up to four times, and each time with the page in its plain
// form after code that didn't get it out. What the engine reports has to be enough to lose no page
// and send none twice, whatever happens to the code.

var (
	errNo      = errors.New("the service didn't take it")
	errUnknown = errors.New("nobody knows whether it arrived")
	errTheirs  = errors.New("the code read the answer and says no")
)

// send is one attempt. The kinds are all those of the plugin, if it has more than the channel.
func send(ctx context.Context, p *Plugin, scope *Scope, title string, kinds []string) error {
	scope = fresh(scope)
	address := scope.Settings["address"]
	out, err := once(ctx, p, api.Opening{Family: "channel", Kind: "ring", Kinds: kinds, Settings: map[string]any{"address": address}},
		Call{Fn: "send", In: api.Page{Title: title, Text: title + "\nmore"}, Scope: scope})
	if err == nil {
		_, err = api.ReadSent(api.Raw(out))
	}
	switch scope.Report().Page {
	case Yes:
		if said, ok := errors.AsType[*api.Problem](err); ok && !said.Ours {
			return errTheirs
		}
		return nil // whatever happened to the code after that
	case No:
		return errNo
	case Unknown:
		return errUnknown
	}
	if _, _, err := scope.Send(ctx, api.Request{Method: "POST", URL: address + "/ring", Delivers: &api.Yes{}}, []byte("plain "+title)); err != nil {
		return err
	}
	switch scope.Report().Page {
	case Yes:
		return nil
	case No:
		return errNo
	}
	return errUnknown
}

func deliver(t *testing.T, p *Plugin, scope *Scope, title string, limit time.Duration, kinds ...string) (said []error) {
	for range 4 {
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		err := send(ctx, p, scope, title, kinds)
		cancel()
		if said = append(said, err); err == nil {
			break
		}
	}
	return said
}

const (
	hands = `const r=fetch(settings.address+"/ring",{method:"POST",delivers:"status",body:page.title}).expect();`
	good  = hands + `return {ref:r.json().id}`
)

func ring(code string) string { return `exports.ring={send({settings},page){` + code + `}}` }

func TestPagesWhenTheCodeBreaks(t *testing.T) {
	for name, c := range map[string]struct {
		code         string
		handle       http.HandlerFunc
		limit        time.Duration
		coded, plain int     // how often it arrived in each form
		said         []error // by each attempt
	}{
		"a good one": {code: good, coded: 1},
		"200, and then the answer breaks off": {code: good, coded: 1, handle: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, "ok")
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}},
		"200, and then an answer that's too large": {code: good, coded: 1, handle: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 5<<20)) }},
		"200, and then an answer that never ends": {code: good, coded: 1, limit: 2 * time.Second, handle: func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "ok")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}},
		"sent on to a login page that answers 200":  {code: good, coded: 4, said: []error{errNo, errNo, errNo, errNo}, handle: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", http.StatusFound) }},
		"no answer at all":                          {code: good, coded: 4, said: []error{errUnknown, errUnknown, errUnknown, errUnknown}, handle: func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }},
		"the sign-in before it gets a 401":          {code: `fetch(settings.address+"/signin",{method:"POST"}).expect();` + good, plain: 1},
		"the sign-in isn't JSON":                    {code: `fetch(settings.address+"/html").json();` + good, plain: 1},
		"the sign-in takes longer than there is":    {code: `fetch(settings.address+"/slow");` + good, plain: 1, limit: 6 * time.Second},
		"an address outside":                        {code: `fetch("https://elsewhere.example.com/x").expect();` + good, plain: 1},
		"too many requests first":                   {code: `for(let i=0;i<100;i++)fetch(settings.address+"/ok");` + good, plain: 1},
		"returns without having done anything":      {code: `return {}`, plain: 1},
		"a title that would be two headers":         {code: strings.Replace(good, "body:", `headers:{title:"a\nb"},body:`, 1), plain: 1},
		"its answer isn't JSON after a yes":         {code: good, coded: 1, handle: func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") }},
		"returns something else after a yes":        {code: hands + `return [1,2]`, coded: 1},
		"a request that fails after a yes":          {code: hands + `fetch(settings.address+"/signin").expect();return {}`, coded: 1},
		"a 200 that says no":                        {code: strings.Replace(good, `"status"`, `{json:{code:0}}`, 1), coded: 4, said: []error{errNo, errNo, errNo, errNo}, handle: func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"code":19}`) }},
		"a 200 that says yes":                       {code: strings.Replace(good, `"status"`, `{json:{code:0}}`, 1), coded: 1, handle: func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"code":0,"id":"1"}`) }},
		"a mistake before":                          {code: `null.x;` + good, plain: 1},
		"a mistake after":                           {code: hands + `null.x`, coded: 1},
		"a loop before":                             {code: `for(;;);`, plain: 1},
		"a loop after":                              {code: hands + `for(;;);`, coded: 1},
		"a regular expression that won't end":       {code: `/^(?=(a+)+$)(a+)+$/.test("a".repeat(40)+"b");` + good, plain: 1},
		"all the memory before":                     {code: `let a=[];for(;;)a.push(new Uint8Array(1e7).fill(1))`, plain: 1},
		"all the memory after":                      {code: hands + `let a=[];for(;;)a.push(new Uint8Array(1e7).fill(1))`, coded: 1},
		"twice":                                     {code: hands + strings.Replace(good, "const r=", "const s=", 1), coded: 1},
		"ten times, and never looks":                {code: `for(let i=0;i<10;i++)fetch(settings.address+"/ring",{method:"POST",delivers:"status",body:page.title})`, coded: 1},
		"code that isn't JavaScript":                {code: `for(`, plain: 1},
		"a second address when the first says no":   {code: strings.Replace(hands, ".expect()", "", 1) + `if(!r.ok)fetch(settings.address+"/ring?2",{method:"POST",delivers:"status",body:page.title}).expect();return {}`, coded: 2, handle: refuseTheFirst()},
		"what's the plugin's fault: it says no":     {code: hands + `throw problem("I say no")`, coded: 4, said: []error{errTheirs, errTheirs, errTheirs, errTheirs}},
		"what's the plugin's fault: it marked none": {code: `fetch(settings.address+"/ring",{method:"POST",body:page.title});return {ref:"1"}`, coded: 1, plain: 1},
		"what's the plugin's fault: the wrong one":  {code: `fetch(settings.address+"/ok",{method:"POST",delivers:"status"});return {ref:"1"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			coded, plain := 0, 0
			scope, s := serving(t, func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				switch r.URL.Path {
				case "/signin":
					w.WriteHeader(http.StatusUnauthorized)
				case "/html":
					fmt.Fprint(w, "<html>")
				case "/slow":
					<-r.Context().Done()
				case "/ring":
					mu.Lock()
					if strings.HasPrefix(string(b), "plain ") {
						plain++
					} else {
						coded++
					}
					mu.Unlock()
					if c.handle != nil {
						c.handle(w, r)
						return
					}
					fmt.Fprint(w, `{"id":"1"}`)
				}
			})
			defer s.CloseClientConnections()
			limit := c.limit
			if limit == 0 {
				limit = 30 * time.Second
			}
			if c.said == nil {
				c.said = []error{nil}
			}
			h := host(t)
			at := time.Now()
			said := deliver(t, h.Plugin(cage.Script, []byte(ring(c.code))), scope, "Photos is down", limit)
			if fmt.Sprint(said) != fmt.Sprint(c.said) {
				t.Errorf("the attempts said %v, want %v", said, c.said)
			}
			mu.Lock()
			defer mu.Unlock()
			if coded != c.coded || plain != c.plain {
				t.Errorf("it arrived %d times from the code and %d times plain, want %d and %d", coded, plain, c.coded, c.plain)
			}
			t.Log("after", time.Since(at).Round(time.Millisecond))
		})
	}
}

func refuseTheFirst() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery == "" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}
}

// The request with the page may use the time that the code has no part of. The code is stopped by
// then, and the page counts as sent.
func TestASlowPage(t *testing.T) {
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(4500 * time.Millisecond) // the code has 4 s of the 6
		fmt.Fprint(w, `{"id":"1"}`)
	})
	at := time.Now()
	if said := deliver(t, plugin(t, ring(good)), scope, "Photos is down", 6*time.Second); len(said) != 1 || said[0] != nil {
		t.Errorf("%v after %v", said, time.Since(at))
	}
}

// Processes that are killed at any moment, a service that breaks off now and then, and other calls of
// the same plugin that crash beside. No page is lost, and none that got an answer goes out again.
func TestPagesUnderFire(t *testing.T) {
	var mu sync.Mutex
	got, answered := map[string]int{}, map[string]int{}
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		time.Sleep(rand.N(5 * time.Millisecond)) //nolint:gosec // no secret
		if r.URL.Path == "/ring" {
			title := strings.TrimPrefix(string(b), "plain ")
			mu.Lock()
			got[title]++
			broken := rand.IntN(8) == 0 //nolint:gosec // no secret
			if !broken {
				answered[title]++
			}
			mu.Unlock()
			if broken {
				panic(http.ErrAbortHandler) // it has the page, and nobody hears of that
			}
		}
		fmt.Fprint(w, `{"id":"1"}`)
	})
	h := host(t)
	h.pause = 50 * time.Millisecond
	p := h.Plugin(cage.Script, []byte(`exports.ring={send({settings},page){fetch(settings.address+"/before");`+good+`}};exports.x={check(){let a=[];for(;;)a.push(new Uint8Array(1e7).fill(1))},tools:{}}`))
	const pages = 120
	stop := make(chan struct{})
	var beside sync.WaitGroup
	beside.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(rand.N(60 * time.Millisecond)): //nolint:gosec // no secret
				h.mu.Lock()
				if p.now != nil {
					p.now.end()
				}
				h.mu.Unlock()
			}
		}
	})
	beside.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = once(t.Context(), p, api.Opening{Family: "tools", Kind: "x", Kinds: []string{"ring", "x"}}, Call{Fn: "check"})
			}
		}
	})
	unknown := make([]int, pages)
	var all sync.WaitGroup
	places := make(chan struct{}, 6)
	for n := range pages {
		all.Go(func() {
			places <- struct{}{}
			defer func() { <-places }()
			said := deliver(t, p, scope, fmt.Sprint("page ", n), 10*time.Second, "ring", "x")
			for i, err := range said {
				if err != nil && !errors.Is(err, errUnknown) {
					t.Errorf("page %d, attempt %d: %v", n, i, err)
				}
				if err != nil {
					unknown[n]++
				}
			}
		})
	}
	all.Wait()
	close(stop)
	beside.Wait()
	for n := range pages {
		title := fmt.Sprint("page ", n)
		if answered[title] > 1 || answered[title] == 0 && unknown[n] < 4 || got[title] > unknown[n]+1 {
			t.Errorf("%s arrived %d times and got %d answers, and %d attempts couldn't tell", title, got[title], answered[title], unknown[n])
		}
	}
	t.Log(startsOf(h), "children started")
}

// What a page got as an answer is known even when the child says nothing any more.
func TestAChildThatDiesWithAPage(t *testing.T) {
	arrived := make(chan struct{})
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(arrived)
		time.Sleep(300 * time.Millisecond)
		fmt.Fprint(w, `{"id":"1"}`)
	})
	p := plugin(t, ring(good))
	go func() {
		<-arrived
		p.host.mu.Lock()
		p.now.end()
		p.host.mu.Unlock()
	}()
	if said := deliver(t, p, scope, "Photos is down", 5*time.Second); len(said) != 1 || said[0] != nil {
		t.Error(said)
	}
}
