package channels

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/zackpollard/firstline/internal/integration"
)

const (
	// A big server's state can come in one message.
	longestFrame = 16 << 20
	// A line that nothing came through for so long is dead, whatever the network says. Something
	// does at least that often, because the other side answers pings.
	silence = time.Minute
	pinging = 20 * time.Second
	// parting is how long the other side has to say goodbye too.
	parting = time.Second
)

// Socket is a WebSocket for a Connection. It answers pings while nobody reads, and notices when the
// line is dead. Its errors never hold the address, which can have a ticket in it, or what the app
// gave as its reason.
type Socket struct {
	conn     *websocket.Conn
	incoming chan []byte
	heard    atomic.Int64
	stop     context.CancelFunc
	done     chan struct{}
	ended    error // once done is closed
	closing  sync.Once
}

// Dial opens a WebSocket through the client that decides where a channel may connect to. The context
// is only for that. The socket stays until it's closed.
func Dial(ctx context.Context, r integration.Runtime, address string) (*Socket, error) {
	s := &Socket{incoming: make(chan []byte, 64), done: make(chan struct{})}
	hear := func(context.Context, []byte) { s.heard.Store(time.Now().UnixNano()) }
	conn, res, err := websocket.Dial(ctx, address, &websocket.DialOptions{ //nolint:bodyclose // The library closes it.
		HTTPClient:     &http.Client{Transport: r.Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		OnPingReceived: func(ctx context.Context, p []byte) bool { hear(ctx, p); return true },
		OnPongReceived: hear,
	})
	switch {
	case err != nil && res != nil && res.StatusCode >= 300:
		return nil, ResponseError(res)
	case err != nil:
		return nil, Unreachable(err)
	}
	conn.SetReadLimit(longestFrame)
	s.conn = conn
	hear(ctx, nil)
	alive, stop := context.WithCancel(context.WithoutCancel(ctx))
	s.stop = stop
	go s.read(alive)
	go s.watch(alive)
	return s, nil
}

func (s *Socket) read(ctx context.Context) {
	defer close(s.done)
	defer s.stop()
	// This does nothing to a line that said goodbye. Any other can take a while.
	defer func() { go func() { _ = s.conn.CloseNow() }() }()
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			s.ended = hungUp(max(0, int(websocket.CloseStatus(err))))
			return
		}
		s.heard.Store(time.Now().UnixNano())
		select {
		case s.incoming <- data:
		case <-ctx.Done():
			s.ended = hungUp(0)
			return
		}
	}
}

func (s *Socket) watch(ctx context.Context) {
	tick := time.NewTicker(pinging)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Since(time.Unix(0, s.heard.Load())) >= silence {
			s.stop()
			return
		}
		ping, cancel := context.WithTimeout(ctx, pinging/2)
		_ = s.conn.Ping(ping) // what counts is whether anything comes back
		cancel()
	}
}

// Next waits for a message. Once the line has ended, what came before that is still returned first.
func (s *Socket) Next(ctx context.Context) ([]byte, error) {
	select {
	case data := <-s.incoming:
		return data, nil
	default:
	}
	select {
	case data := <-s.incoming:
		return data, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
	}
	select {
	case data := <-s.incoming:
		return data, nil
	default:
		return nil, s.ended
	}
}

// Send writes a message as JSON.
func (s *Socket) Send(ctx context.Context, message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return errors.New("could not encode a message to the chat app")
	}
	if s.conn.Write(ctx, websocket.MessageText, data) != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrClosed
	}
	return nil
}

// Close hangs up. 1000 says goodbye for good, and an app that wants to go on from here on its next
// line may need another code. It takes a second at most, also when the other side is gone.
func (s *Socket) Close(code int) {
	s.closing.Do(func() {
		said := make(chan struct{})
		go func() {
			defer close(said)
			_ = s.conn.Close(websocket.StatusCode(code), "")
		}()
		select {
		case <-said:
		case <-time.After(parting):
		}
		s.stop()
		<-s.done
	})
}

// hungUp is the end of a line, with the code that the other side gave for it, or 0 without one.
type hungUp int

func (hungUp) Error() string        { return ErrClosed.Error() }
func (hungUp) Is(target error) bool { return target == ErrClosed }

// CloseCode is why the other side hung up, and 0 if it didn't say.
func CloseCode(err error) int {
	code, _ := errors.AsType[hungUp](err)
	return int(code)
}
