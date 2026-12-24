package channels_test

import (
	"context"
	"crypto/sha1" //nolint:gosec // for the opening of a WebSocket
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

const ticket = "wss://line.example.invalid/?ticket=private-value"

// far is the other side of a socket. It says nothing by itself, and answers pings while it reads.
func far(t *testing.T, does func(context.Context, *websocket.Conn)) *channels.Socket {
	t.Helper()
	s, err := channels.Dial(t.Context(), channelstest.Runtime(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		does(context.WithoutCancel(r.Context()), conn)
	})), ticket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(1000) })
	return s
}

func reads(ctx context.Context, conn *websocket.Conn) { _, _, _ = conn.Read(ctx) }

// A line that says nothing for an hour is fine, as long as somebody is there.
func TestAQuietLineIsNotDead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := far(t, reads)
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		if _, err := s.Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Error("it ended with", err)
		}
		if err := s.Send(t.Context(), "still there"); err != nil {
			t.Error(err)
		}
	})
}

// Nobody would hear a press on a line whose other side is gone, and a network doesn't always say so.
func TestADeadLineEnds(t *testing.T) {
	hang := func(conn chan struct{}) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if c, err := websocket.Accept(w, r, nil); err == nil {
				<-conn
				_ = c.CloseNow()
			}
		}
	}
	for name, server := range map[string]func(chan struct{}) http.HandlerFunc{
		"what's sent is stuck":  hang,
		"what's sent goes away": func(chan struct{}) http.HandlerFunc { return swallows },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				over := make(chan struct{})
				defer close(over)
				s, err := channels.Dial(t.Context(), channelstest.Runtime(t, server(over)), ticket)
				if err != nil {
					t.Fatal(err)
				}
				began := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
				defer cancel()
				if _, err := s.Next(ctx); !errors.Is(err, channels.ErrClosed) {
					t.Error("it ended with", err)
				}
				if took := time.Since(began); took > 2*time.Minute {
					t.Error("that took", took)
				}
				began = time.Now()
				s.Close(1000)
				if took := time.Since(began); took > time.Second {
					t.Error("hanging up took", took)
				}
			})
		})
	}
}

// swallows accepts a WebSocket by hand, takes whatever is sent and never says a word again.
func swallows(w http.ResponseWriter, r *http.Request) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	key := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11")) //nolint:gosec // the protocol says so
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(key[:]))
	_, _ = io.Copy(io.Discard, conn)
}

// The next replica waits for this one to hang up.
func TestHangingUpTakesNoLongerThanASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hang := make(chan struct{})
		defer close(hang)
		s := far(t, func(context.Context, *websocket.Conn) { <-hang })
		began := time.Now()
		s.Close(1000)
		s.Close(1000)
		if took := time.Since(began); took > time.Second {
			t.Error("it took", took)
		}
		if _, err := s.Next(t.Context()); !errors.Is(err, channels.ErrClosed) {
			t.Error("a closed line says", err)
		}
	})
}

// What came before the end still counts, also a big one. Why it ended is a number, and never the
// other side's own words.
func TestTheEndOfALine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		big := strings.Repeat("a", 2<<20)
		s := far(t, func(ctx context.Context, conn *websocket.Conn) {
			for _, text := range []string{"first", big} {
				if err := conn.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
					t.Error(err)
				}
			}
			_ = conn.Close(4014, "private-value")
		})
		time.Sleep(time.Second)
		for _, want := range []string{"first", big} {
			if got, err := s.Next(t.Context()); err != nil || string(got) != want {
				t.Error("what came before it is lost:", len(got), err)
			}
		}
		_, err := s.Next(t.Context())
		if !errors.Is(err, channels.ErrClosed) || channels.CloseCode(err) != 4014 || strings.Contains(err.Error(), "private") {
			t.Error("it ended with", channels.CloseCode(err), err)
		}
	})
}

// An address can have a ticket in it, so no error may repeat it. A redirect could lead anywhere.
func TestALineThatIsNotOpened(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for status, refused := range map[int]bool{401: true, 429: false, 302: false, 500: false, 200: false, 0: false} {
			asked := 0
			_, err := channels.Dial(t.Context(), channelstest.Runtime(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked++
				if status == 0 { // it hangs up without a word
					panic(http.ErrAbortHandler)
				}
				if asked > 1 { // it was led somewhere else
					return
				}
				w.Header().Set("Location", ticket)
				w.Header().Set("Retry-After", "45")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("private-value"))
			})), ticket)
			if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "invalid") {
				t.Errorf("after a %d: %v", status, err)
			}
			if channels.Refused(err) != refused || asked != 1 {
				t.Errorf("after a %d it's refused: %t, after %d requests", status, channels.Refused(err), asked)
			}
			if wait := channels.RetryAfter(err, time.Now()); status == 429 && wait != 45*time.Second {
				t.Error("it should wait for", wait)
			}
		}
	})
}

// A socket goes through the same client as any request, so it can't reach a private address either.
func TestALineGoesNowhereElse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("it got there") }))
	defer server.Close()
	r := integration.NewRuntime(outbound.Client(outbound.Options{PublicOnly: true}), clock.System, slog.New(slog.DiscardHandler))
	if _, err := channels.Dial(t.Context(), r, strings.Replace(server.URL, "http", "ws", 1)); err == nil {
		t.Error("it connected to a private address")
	}
}
