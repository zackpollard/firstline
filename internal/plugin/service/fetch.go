package service

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

const fetchTime = 20 * time.Second

func port(u *url.URL) string {
	return cmp.Or(u.Port(), map[string]string{"http": "80", "https": "443"}[u.Scheme])
}

// Fetch gets a plugin's file from an address that an admin entered. That may be in their own
// network. A redirect may only lead somewhere public, because somebody else chose where.
func Fetch(ctx context.Context, address string) (raw []byte, origin string, err error) {
	invalid := func(format string, args ...any) ([]byte, string, error) {
		return nil, "", domain.Invalid("address", format, args...)
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || domain.Visible(address) != address {
		return invalid("must start with https://, without a name or password in it")
	}
	client := outbound.Client(outbound.Options{Timeout: fetchTime, PublicOnly: true, Allow: []string{u.Hostname()}, Redirects: true})
	defer client.CloseIdleConnections()
	follow := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Referer") // it's the whole address, which can hold a token
		if strings.EqualFold(req.URL.Hostname(), u.Hostname()) && port(req.URL) != port(u) {
			return outbound.ErrPrivate // only what was entered may be private, not everything on that host
		}
		return follow(req, via)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return invalid("isn't one that Firstline can use")
	}
	resp, err := client.Do(req)
	if errors.Is(err, outbound.ErrPrivate) {
		return invalid("redirects into a private network")
	}
	if err != nil {
		return invalid("didn't answer, or not in time. Download the file and choose it here instead")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return invalid("answered with status %d instead of a file", resp.StatusCode)
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, file.MaxSize+1))
	if err != nil {
		return invalid("stopped before the file was complete")
	}
	if len(raw) > file.MaxSize {
		return invalid("has a file of more than 2 MB. A plugin can have up to 256 KB without code and 2 MB with code")
	}
	// What's after the path can hold a token.
	return raw, "https://" + u.Host + u.EscapedPath(), nil
}
