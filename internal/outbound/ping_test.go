package outbound

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/icmp"
)

func TestPing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
		if l, err := net.Listen("tcp", net.JoinHostPort(host, "0")); err != nil {
			t.Logf("skipping %s: %v", host, err)
			continue
		} else {
			l.Close()
		}
		took, err := Ping(ctx, host)
		if errors.Is(err, errPingRefused) {
			t.Skip(err)
		}
		if err != nil || took <= 0 || took > time.Second {
			t.Errorf("%s: %s, %v", host, took, err)
		}
	}
}

func TestPingWithoutAnAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, err := Ping(ctx, "192.0.2.1"); err == nil { // kept free for examples
		t.Fatal("somebody answered")
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Fatal("it waited", took)
	}
	if _, err := Ping(ctx, "gone.invalid"); err == nil {
		t.Fatal("found a name that can't exist")
	}
}

func TestPingSaysWhatToSetWhenItIsForbidden(t *testing.T) {
	defer func() { listenICMP = icmp.ListenPacket }()
	listenICMP = func(string, string) (*icmp.PacketConn, error) {
		return nil, os.NewSyscallError("socket", syscall.EACCES)
	}
	if _, err := Ping(t.Context(), "127.0.0.1"); err == nil || !strings.Contains(err.Error(), "net.ipv4.ping_group_range to 0 2147483647") {
		t.Fatal(err)
	}
}
