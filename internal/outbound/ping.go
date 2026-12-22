package outbound

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"slices"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// ErrPingRefused is about this system, and says nothing about the host.
var ErrPingRefused = errors.New("this system doesn't let Firstline ping. Set net.ipv4.ping_group_range to 0 2147483647")

var listenICMP = icmp.ListenPacket // tests replace it

// Ping sends up to three echoes, a second apart at most, and returns how long the first one that
// comes back took. It needs a deadline, and no root: the system hands out such sockets itself.
func Ping(ctx context.Context, host string) (time.Duration, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return 0, err
	}
	// Many homes have no IPv6 to the outside, while names there have both.
	ip := ips[max(0, slices.IndexFunc(ips, func(a netip.Addr) bool { return a.Unmap().Is4() }))].Unmap()
	network, local, protocol := "udp4", "0.0.0.0", 1
	ask, answer := icmp.Type(ipv4.ICMPTypeEcho), icmp.Type(ipv4.ICMPTypeEchoReply)
	if ip.Is6() {
		network, local, protocol = "udp6", "::", 58
		ask, answer = ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply
	}
	conn, err := listenICMP(network, local)
	if errors.Is(err, fs.ErrPermission) {
		return 0, ErrPingRefused
	}
	if err != nil {
		return 0, fmt.Errorf("couldn't open a socket to ping: %w", err)
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	const echoes = 3
	deadline, _ := ctx.Deadline()
	apart := min(time.Until(deadline)/echoes, time.Second)
	mark := make([]byte, 16) // some systems show every program all the answers
	_, _ = rand.Read(mark)
	var sent [echoes]time.Time
	buf := make([]byte, 1500)
	for seq := range echoes {
		packet, err := (&icmp.Message{Type: ask, Body: &icmp.Echo{Seq: seq, Data: mark}}).Marshal(nil)
		if err != nil {
			return 0, err
		}
		sent[seq] = time.Now()
		if _, err := conn.WriteTo(packet, &net.UDPAddr{IP: ip.AsSlice(), Zone: ip.Zone()}); err != nil {
			return 0, err
		}
		until := sent[seq].Add(apart)
		if seq == echoes-1 {
			until = deadline
		}
		if err := conn.SetReadDeadline(until); err != nil {
			return 0, err
		}
		for {
			n, _, err := conn.ReadFrom(buf)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break
			}
			if err != nil {
				return 0, errors.Join(ctx.Err(), err)
			}
			m, err := icmp.ParseMessage(protocol, buf[:n])
			if err != nil || m.Type != answer {
				continue
			}
			if echo, ok := m.Body.(*icmp.Echo); ok && echo.Seq <= seq && bytes.Equal(echo.Data, mark) {
				return time.Since(sent[echo.Seq]), nil
			}
		}
	}
	return 0, context.DeadlineExceeded
}
