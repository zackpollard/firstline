package runner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var errDenied = errors.New("target is not allowed on this host")

func (c config) allowsNetwork(address string) bool {
	host, port, err := net.SplitHostPort(address)
	n, numErr := strconv.ParseUint(port, 10, 16)
	if err != nil || numErr != nil || n == 0 || host == "" || strings.ContainsAny(host, "/%@\\") {
		return false
	}
	for _, target := range c.Network {
		h, p, err := net.SplitHostPort(target)
		if err == nil && p == port && (strings.EqualFold(h, host) || domain.Glob(h, host)) {
			return true
		}
	}
	return false
}

func (c config) checkURL(u *url.URL) error {
	if u.User != nil || u.Opaque != "" || u.Scheme != "http" && u.Scheme != "https" {
		return errDenied
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	if !c.allowsNetwork(net.JoinHostPort(u.Hostname(), port)) {
		return errDenied
	}
	return nil
}

func (c config) httpCheck(ctx context.Context, a runnerproto.Arguments) (string, error) {
	req, err := http.NewRequestWithContext(ctx, a.String("method"), a.String("url"), nil)
	if err != nil || c.checkURL(req.URL) != nil {
		return "", errDenied
	}
	client := outbound.Client(outbound.Options{})
	redirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if err := c.checkURL(next.URL); err != nil {
			return err
		}
		return redirect(next, via)
	}
	req.Close = true
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errDenied) {
			return "", errDenied
		}
		return "", errors.New("HTTP request failed")
	}
	defer resp.Body.Close()
	return fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode)), nil
}

func (c config) tcpCheck(ctx context.Context, address string) (string, error) {
	if !c.allowsNetwork(address) {
		return "", errDenied
	}
	conn, err := outbound.Dialer(outbound.Options{})(ctx, "tcp", address)
	if err != nil {
		return "", errors.New("TCP connection failed")
	}
	defer conn.Close()
	return "TCP connection succeeded", nil
}
