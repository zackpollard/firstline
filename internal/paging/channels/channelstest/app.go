package channelstest

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
)

// App plays a chat app in a test: its servers, and the people who use it. It has to answer the way
// the app's documentation says, also about limits and refusals. Otherwise a test proves nothing. It's
// used from several goroutines, and in a synctest bubble, so it uses the time package for the time.
type App interface {
	// ServeHTTP gets everything that the adapter sends, whatever the host.
	http.Handler
	// People are two accounts: one that has a channel, and somebody else.
	People() (owner, other string)
	// Posts are the messages that are there now, the way people see them, the oldest first.
	Posts() []Post
	// Told is what one person was shown alone.
	Told(account string) []string
	// Press presses the button with that label on a message. The form is what they enter in the
	// window that opens then, for a button that Asks. It's false if there's no such button to press.
	Press(account, message, label, form string) bool
	// Say has somebody write something.
	Say(Said)
	// Again brings the last press or text once more, the way the app does when it can't know that it
	// got there.
	Again()
	// Unconfirmed is how many presses and texts the app didn't hear about in time.
	Unconfirmed() int
	// Lines is how many connections are open now.
	Lines() int
	// Drop cuts the connection without a word, and Renew asks for another one the way the app does.
	Drop()
	Renew()
	// Fail refuses every request with that status from now on, in the app's own way. A 429 asks for 45
	// seconds. 0 ends that.
	Fail(status int)
	// Remove deletes a message. What becomes of a thread that hangs from it is up to the app.
	Remove(message string)
	// RemoveThread deletes a thread with everything in it, and is false if nobody can do that there.
	// Its ID can be the one of the message that it hangs from.
	RemoveThread(id string) bool
	// Requests counts what was asked of the servers.
	Requests() int
}

// Post is a message the way people see it.
type Post struct {
	ID, Room, Thread, Reply string
	// Text is all that somebody can read outside of code and buttons, without the app's markup.
	Text string
	// Code is what's in each block of code.
	Code []string
	// Links are those whose text isn't their address, and the app's previews.
	Links   []Link
	Buttons []Button
	// Mentions are the accounts that are mentioned, and "everybody" for any group of them.
	Mentions []string
	// Loud means that people hear it with the app's usual settings.
	Loud bool
}
type Link struct{ Text, URL string }

// Button is dead when it only says something.
type Button struct {
	Label, URL string
	Dead       bool
}

// Said is something that a person writes. In a private chat with the bot the room is their account.
type Said struct {
	Account, Room, Thread, Reply, Text string
	Forwarded                          bool
	// ToBot mentions the bot, or replies to it.
	ToBot bool
}

// wire is a network that only leads to one server. Nothing in it needs the real network or the real
// time.
type wire struct {
	calls chan net.Conn
	done  chan struct{}
	mu    sync.Mutex
	ends  []net.Conn
}

func (w *wire) Accept() (net.Conn, error) {
	select {
	case c := <-w.calls:
		return c, nil
	case <-w.done:
		return nil, net.ErrClosed
	}
}
func (*wire) Close() error   { return nil }
func (*wire) Addr() net.Addr { return &net.TCPAddr{} }

func (w *wire) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	here, there := net.Pipe()
	w.mu.Lock()
	w.ends = append(w.ends, here, there)
	w.mu.Unlock()
	select {
	case w.calls <- there:
		return here, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.done:
		return nil, net.ErrClosed
	}
}

func (w *wire) cut() {
	close(w.done)
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.ends {
		_ = c.Close()
	}
}

// Client sends every request to the handler, also WebSockets and those over HTTPS, until the test
// ends.
func Client(t *testing.T, h http.Handler) *http.Client {
	w := &wire{calls: make(chan net.Conn), done: make(chan struct{})}
	server := &http.Server{Handler: h, ReadHeaderTimeout: time.Minute, ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)}
	served := make(chan struct{})
	go func() { defer close(served); _ = server.Serve(w) }()
	transport := &http.Transport{DialContext: w.dial, DialTLSContext: w.dial}
	t.Cleanup(func() {
		w.cut()
		transport.CloseIdleConnections()
		_ = server.Close()
		<-served
	})
	return &http.Client{Transport: transport, Timeout: time.Minute}
}

// Runtime is what an adapter gets to reach the app.
func Runtime(t *testing.T, app http.Handler) integration.Runtime {
	return integration.NewRuntime(Client(t, app), clock.System, slog.New(slog.DiscardHandler))
}
