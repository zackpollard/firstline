package runner

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// reportClient is a client with the given slots, a frozen clock and a host that may send
// the requests its configuration lists. Calls are started with start, as a session starts them.
func reportClient(t *testing.T, yaml string, slots, reports int) (*client, *clock.Fake, ed25519.PrivateKey) {
	t.Helper()
	clk := clock.NewFake(time.Unix(1000, 0))
	c, private := reportClientWithClock(t, yaml, slots, reports, clk)
	return c, clk, private
}

// reportClientWithClock is reportClient with the clock the test chooses, for the tests
// that need real time to pass.
func reportClientWithClock(t *testing.T, yaml string, slots, reports int, clk clock.Clock) (*client, ed25519.PrivateKey) {
	t.Helper()
	h := testHost(t, yaml)
	s, err := openState(filepath.Join(h.root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.dir.Close() })
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	s.ID, s.CoreKey = "host", public
	c := &client{
		host: h, state: s, clock: clk, log: slog.New(slog.DiscardHandler),
		ready: make(chan struct{}, 1), slots: make(chan struct{}, slots), reports: make(chan struct{}, reports), probes: make(chan struct{}, 8),
	}
	return c, private
}

// reportCall makes a call that asks an app for a report, signed by the core.
func reportCall(t *testing.T, core ed25519.PrivateKey, id, url string, timeout int64, deadline time.Time) runnerproto.Call {
	t.Helper()
	args, err := json.Marshal(exchange.Request{
		Method: "GET", URL: url,
		Read:           &appreport.Rules{Text: []string{"message"}},
		TimeoutSeconds: timeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	call := runnerproto.Call{ID: id, Tool: runnerproto.RequestTool, Class: domain.ClassPlatform, Args: args, Deadline: deadline}
	call.Sign(core, "host")
	return call
}

// trialCall makes a call that sends a request without reading a report: it uses the shared slots.
func trialCall(t *testing.T, core ed25519.PrivateKey, id, url string, deadline time.Time) runnerproto.Call {
	t.Helper()
	args, err := json.Marshal(exchange.Request{Method: "GET", URL: url})
	if err != nil {
		t.Fatal(err)
	}
	call := runnerproto.Call{ID: id, Tool: runnerproto.RequestTool, Class: domain.ClassPlatform, Args: args, Deadline: deadline}
	call.Sign(core, "host")
	return call
}

// pendingOf waits for the result of a call and returns it.
func pendingOf(t *testing.T, c *client, id string) runnerproto.Result {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		for _, r := range c.state.pending() {
			if r.ID == id {
				return r
			}
		}
	}
	t.Fatalf("no result of %s", id)
	return runnerproto.Result{}
}

// Rule 7: a wait that somebody cancelled, as when the runner stops, is not the app's
// fault. The runner refuses the call, so the server says nobody could ask, instead of
// blaming the app for not answering in time.
func TestAReportWhoseWaitIsCancelledIsNotTheAppsFault(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second)
		fmt.Fprint(w, `[]`)
	}))
	defer app.Close()
	c, clk, core := reportClient(t, "requests: ['"+app.URL+"']\n", 1, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	c.start(ctx, reportCall(t, core, "rep1", app.URL, 30, clk.Now().Add(time.Minute)), nil)
	c.workers.Wait()
	result := pendingOf(t, c, "rep1")
	if !strings.HasPrefix(result.Output, runnerproto.DidNotRun) {
		t.Errorf("the app is blamed for the cancelled wait: %+v", result)
	}
	if strings.Contains(result.Output, "didn't answer within") {
		t.Errorf("blamed for not answering in time: %q", result.Output)
	}
}

// Rule 7: waiting for a free slot is not charged to the app. Its own time starts when the
// slot is taken, so an app that answers within its time is not cut short by the wait.
func TestAReportsTimeStartsWhenItsSlotIsTaken(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		fmt.Fprint(w, `[{"message":"Disk full"}]`)
	}))
	defer app.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(7 * time.Second) // holds the one slot
		fmt.Fprint(w, `[]`)
	}))
	defer slow.Close()
	c, clk, core := reportClient(t, "requests: ['"+app.URL+"', '"+slow.URL+"']\n", 1, 1)

	// The first report holds the only slot for seven seconds.
	c.start(t.Context(), reportCall(t, core, "hold", slow.URL, 30, clk.Now().Add(time.Minute)), nil)
	time.Sleep(500 * time.Millisecond) // let it take the slot
	// The second report waits for the slot. The app answers in two seconds and may take
	// three; the wait must not eat into those three.
	c.start(t.Context(), reportCall(t, core, "wait", app.URL, 3, clk.Now().Add(time.Minute)), nil)
	c.workers.Wait()
	result := pendingOf(t, c, "wait")
	if result.IsError || !strings.Contains(result.Output, "Disk full") {
		t.Errorf("the wait for the slot cut the app short: %+v", result)
	}
}

// Rule 7: if less than the app's whole time is left before the deadline, the host was busy
// with other calls or its clock is ahead. The call is refused in those words, not answered
// with a problem that blames the app.
func TestAReportWhoseWholeTimeDoesNotFitIsRefused(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"message":"Disk full"}]`)
	}))
	defer app.Close()
	c, clk, core := reportClient(t, "requests: ['"+app.URL+"']\n", 1, 1)
	// The deadline is ten seconds away, but the app may take thirty.
	c.start(t.Context(), reportCall(t, core, "rep1", app.URL, 30, clk.Now().Add(10*time.Second)), nil)
	c.workers.Wait()
	result := pendingOf(t, c, "rep1")
	want := runnerproto.NotRun("the host was busy with other calls, or its clock is wrong")
	if result.Output != want {
		t.Errorf("got %+v, want %q", result, want)
	}
}

// The clock is looked at again once the slot is taken: a report whose whole time no
// longer fits before its deadline is refused, in the words of a host that was busy, not
// answered with a problem that blames the app. Real time must pass for this one.
func TestAReportWhoseTimeNoLongerFitsAfterTheWaitIsRefused(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second) // holds the only report slot
		fmt.Fprint(w, `[]`)
	}))
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	}))
	defer fast.Close()
	c, core := reportClientWithClock(t, "requests: ['"+slow.URL+"', '"+fast.URL+"']\n", 1, 1, clock.System)

	// The first report holds the only slot for three seconds.
	c.start(t.Context(), reportCall(t, core, "hold", slow.URL, 30, time.Now().Add(time.Minute)), nil)
	time.Sleep(500 * time.Millisecond) // let it take the slot

	// The second may take five seconds and its deadline is five and a half away. The slot
	// comes free after three, so less than its whole time is left when it is taken.
	c.start(t.Context(), reportCall(t, core, "wait", fast.URL, 5, time.Now().Add(5500*time.Millisecond)), nil)
	c.workers.Wait()
	result := pendingOf(t, c, "wait")
	want := runnerproto.NotRun("the host was busy with other calls, or its clock is wrong")
	if result.Output != want {
		t.Errorf("got %+v, want %q", result, want)
	}
}

// A report that waits for a slot while the runner is stopped says so, rather than that
// the host was busy. A call that isn't a report keeps its text.
func TestAReportThatWaitedWhileTheRunnerStoppedSaysSo(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second) // holds the only report slot
		fmt.Fprint(w, `[]`)
	}))
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	}))
	defer fast.Close()
	c, clk, core := reportClient(t, "requests: ['"+slow.URL+"', '"+fast.URL+"']\n", 1, 1)

	// The first report holds the only slot.
	c.start(t.Context(), reportCall(t, core, "hold", slow.URL, 30, clk.Now().Add(time.Minute)), nil)
	time.Sleep(500 * time.Millisecond) // let it take the slot

	// The second waits for the slot, and the runner is stopped while it waits.
	ctx, cancel := context.WithCancel(t.Context())
	c.start(ctx, reportCall(t, core, "wait", fast.URL, 30, clk.Now().Add(time.Minute)), nil)
	time.Sleep(300 * time.Millisecond) // let it wait for the slot
	cancel()
	c.workers.Wait()
	result := pendingOf(t, c, "wait")
	want := runnerproto.NotRun("the runner was stopped while it waited")
	if result.Output != want {
		t.Errorf("got %+v, want %q", result, want)
	}

	// A call that isn't a report waits for a shared slot and keeps its text.
	c.slots <- struct{}{} // hold the only shared slot
	ctx2, cancel2 := context.WithCancel(t.Context())
	c.start(ctx2, trialCall(t, core, "trial", fast.URL, clk.Now().Add(time.Minute)), nil)
	time.Sleep(300 * time.Millisecond) // let it wait for the slot
	cancel2()
	<-c.slots
	c.workers.Wait()
	trial := pendingOf(t, c, "trial")
	wantTrial := runnerproto.NotRun("the host was busy with other calls until the deadline")
	if trial.Output != wantTrial {
		t.Errorf("got %+v, want %q", trial, wantTrial)
	}
}

// Rule 8: eight slow apps must not block a host. App reports have appReportSlots slots of
// their own, as probes have, so the responder's calls still run while slow apps are asked,
// and no more than that many reports run at once.
func TestAppReportsHaveSlotsOfTheirOwn(t *testing.T) {
	var concurrent, max atomic.Int32
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := concurrent.Add(1)
		defer concurrent.Add(-1)
		for {
			if m := max.Load(); n <= m || max.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(4 * time.Second)
		fmt.Fprint(w, `[]`)
	}))
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	}))
	defer fast.Close()
	c, clk, core := reportClient(t, "requests: ['"+slow.URL+"', '"+fast.URL+"']\n", 8, appReportSlots)

	// Eight slow reports, and a tool call besides them.
	for i := 0; i < 8; i++ {
		c.start(t.Context(), reportCall(t, core, fmt.Sprintf("rep%d", i), slow.URL, 30, clk.Now().Add(time.Minute)), nil)
	}
	started := time.Now()
	c.start(t.Context(), trialCall(t, core, "trial", fast.URL, clk.Now().Add(time.Minute)), nil)
	trial := pendingOf(t, c, "trial")
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("the tool call waited %s for the reports to free a slot", took)
	}
	if trial.IsError {
		t.Errorf("the tool call failed: %+v", trial)
	}
	c.workers.Wait()
	if got := max.Load(); got != appReportSlots {
		t.Errorf("at most %d reports ran at once, want %d", got, appReportSlots)
	}
}
