package mail

import (
	"bufio"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/core"
)

// server accepts one message and returns it.
func server(t *testing.T, reply, goodbye string) (port int, received <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	out := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		io.WriteString(conn, "220 test\r\n")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch strings.ToUpper(strings.Fields(line + " x")[0]) {
			case "DATA":
				io.WriteString(conn, "354 go\r\n")
				var msg strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					msg.WriteString(l)
				}
				out <- msg.String()
				io.WriteString(conn, reply+"\r\n")
			case "QUIT":
				if goodbye != "" {
					io.WriteString(conn, goodbye+"\r\n")
				}
				return
			default:
				io.WriteString(conn, "250 ok\r\n")
			}
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, out
}

func TestSend(t *testing.T) {
	port, received := server(t, "250 ok", "221 bye")
	s := New(config.SMTP{Host: "127.0.0.1", Port: port, From: "Firstline <page@example.com>", TLS: "none"}, clock.System)
	err := s.Send(context.Background(), core.Mail{
		To: "ada@example.com", Subject: "Photos is down — café\r\nBcc: everyone@example.com", Text: "Line one\nacknowledge: https://example.com/ack/abc",
		HTML: "<p>Hi</p>", Headers: map[string]string{"list-unsubscribe": "<https://example.com/u>"},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(<-received))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" {
		t.Fatal("a subject added a header")
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if !strings.HasPrefix(subject, "Photos is down — café") || msg.Header.Get("List-Unsubscribe") == "" || msg.Header.Get("Message-Id") == "" {
		t.Fatalf("%v", msg.Header)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	for _, want := range []string{"acknowledge: https://example.com/ack/abc", "<p>Hi</p>"} {
		p, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if body, _ := io.ReadAll(p); !strings.Contains(string(body), want) {
			t.Fatalf("%q isn't in %q", want, body)
		}
	}
}

func TestNotSetUp(t *testing.T) {
	if err := New(config.SMTP{}, clock.System).Send(context.Background(), core.Mail{To: "a@b.c"}); err == nil {
		t.Fatal("no error without a server")
	}
}

func TestDeliveryDependsOnDataReply(t *testing.T) {
	for _, tc := range []struct {
		reply, goodbye string
		sent           bool
	}{
		{"250 accepted", "", true},
		{"250 accepted", "421 closing", true},
		{"550 rejected", "221 bye", false},
	} {
		t.Run(tc.reply+tc.goodbye, func(t *testing.T) {
			port, _ := server(t, tc.reply, tc.goodbye)
			s := New(config.SMTP{Host: "127.0.0.1", Port: port, From: "page@example.com", TLS: "none"}, clock.NewFake(time.Unix(1000, 0)))
			if err := s.Send(t.Context(), core.Mail{To: "ada@example.com", Text: "Update"}); (err == nil) != tc.sent {
				t.Fatalf("sent = %v, error = %v", tc.sent, err)
			}
		})
	}
}
