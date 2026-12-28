package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

var errDenied = errors.New(runnerproto.NotAllowed)

func (c config) allowsNetwork(address string) bool {
	return c.approved.address != "" && strings.EqualFold(address, c.approved.address) || runnerproto.AllowsNetwork(c.Network, address)
}

func (c config) checkURL(u *url.URL) error {
	address, err := runnerproto.URLAddress(u)
	if err != nil {
		return err
	}
	if !c.allowsNetwork(address) {
		return denied("network", c.Network)
	}
	return nil
}

func (c config) httpCheck(ctx context.Context, a runnerproto.Arguments) (string, error) {
	req, err := http.NewRequestWithContext(ctx, a.String("method"), a.String("url"), nil)
	if err != nil {
		return "", errors.New("the URL is invalid")
	}
	if err := c.checkURL(req.URL); err != nil {
		return "", err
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
		// The URL is the caller's own and may hold a token. Only the reason matters.
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err
		}
		return "", fmt.Errorf("the HTTP request failed: %w", err)
	}
	defer resp.Body.Close()
	return fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode)), nil
}

func (c config) tcpCheck(ctx context.Context, address string) (string, error) {
	if !c.allowsNetwork(address) {
		return "", denied("network", c.Network)
	}
	conn, err := outbound.Dialer(outbound.Options{})(ctx, "tcp", address)
	if err != nil {
		return "", fmt.Errorf("the TCP connection failed: %w", err)
	}
	defer conn.Close()
	return "TCP connection succeeded", nil
}
