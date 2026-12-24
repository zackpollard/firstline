package secretstores

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"

	"github.com/zackpollard/firstline/internal/integration"
)

// most is how much of an answer Firstline reads, and mostValues is how many values it may have.
// That's a list of about 10,000 secrets. The number needs a limit of its own, because {} takes two
// bytes in the answer and more than a hundred once it's decoded.
const (
	most       = 8 << 20
	mostValues = 1 << 18
)

var (
	// ErrOther is for an answer that this kind of store wouldn't give.
	ErrOther = errors.New("something else answers there. Check the address, and that no sign-in page is in front of it")
	// ErrLarge is for a store with more in it than Firstline reads.
	ErrLarge = errors.New("its answer is too large. Keep what Firstline needs in a place of its own")

	errSilent    = errors.New("it didn't answer. Check its address, and that it's running")
	errSlow      = errors.New("it didn't answer in time. Check its address, and that no firewall is in between")
	errName      = errors.New("no server has that name. Check its address")
	errClosed    = errors.New("nothing answers at that port. Check its address, and that it's running")
	errPlain     = errors.New("it doesn't use HTTPS at that port. Use the port for HTTPS, or start its address with http://")
	errHTTPS     = errors.New("it wants HTTPS. Start its address with https://")
	errMoved     = errors.New("it sends everybody on to another address. Enter the one you end up at, and check that no sign-in page is in front of it")
	errAuthority = errors.New("its certificate is from an authority that Firstline doesn't know. If that's your own, add the authority's certificate to Firstline")
	errOtherName = errors.New("its certificate is for another name. Use the name in the certificate as its address")
	errCert      = errors.New("its certificate isn't valid. It may have expired")
	errBusy      = errors.New("it's had too many requests. Try again in a few minutes")
	errBroken    = errors.New("it's there, but can't answer right now. Check that all of it is running, and look at its log")
)

// Root is a store's address without the path of its API, for a store whose documentation writes it
// both ways.
func Root(address, api string) string {
	address = strings.TrimRight(address, "/")
	if root, ok := strings.CutSuffix(address, api); ok && !strings.HasSuffix(root, ":/") { // in http://api, that's the host
		return root
	}
	return address
}

// Ask sends a request to a store and decodes the JSON that it answers with into out. What goes
// wrong is said in fixed words, because an error could hold the address and an answer a secret.
// refused says what an answer with a status from 400 to 499 means in this kind of store.
func Ask(client integration.HTTP, req *http.Request, out any, refused func(status int, answer []byte) error) error {
	err := ask(client, req, out, refused)
	host := req.URL.Hostname()
	ip, _ := netip.ParseAddr(host)
	if (errors.Is(err, errClosed) || errors.Is(err, ErrOther)) && (ip.IsLoopback() || host == "localhost") {
		return fmt.Errorf("%w. If Firstline runs in a container, localhost is that container. Use the store's address on your network", err)
	}
	return err
}

func ask(client integration.HTTP, req *http.Request, out any, refused func(int, []byte) error) error {
	res, err := client.Do(req)
	if err != nil {
		return unreachable(err)
	}
	defer res.Body.Close()
	switch res.StatusCode / 100 {
	case 2, 4:
	case 3:
		if to, err := res.Location(); err == nil && req.URL.Scheme == "http" && to.Scheme == "https" && to.Hostname() == req.URL.Hostname() {
			return errHTTPS
		}
		return errMoved
	case 5:
		return errBroken
	default: // another protocol keeps the connection open, so there's no end to read to
		return ErrOther
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	switch {
	case err != nil:
		return unreachable(err)
	case res.StatusCode == http.StatusTooManyRequests:
		return errBusy
	case res.StatusCode == http.StatusBadRequest && req.URL.Scheme == "http" && strings.Contains(string(body), "HTTPS"):
		return errHTTPS // what Go, nginx and others say to plain HTTP at a port for HTTPS
	case len(body) > most || values(body) > mostValues:
		return ErrLarge
	case !json.Valid(body):
		return ErrOther
	case res.StatusCode/100 == 4:
		return refused(res.StatusCode, body)
	case json.Unmarshal(body, out) != nil:
		return ErrOther
	}
	return nil
}

// values is how many values some JSON has at most. One of these comes before each but the first.
func values(body []byte) int {
	return 1 + bytes.Count(body, []byte(",")) + bytes.Count(body, []byte("[")) + bytes.Count(body, []byte("{"))
}

// unreachable says why there's no answer. The original error holds the address.
func unreachable(err error) error {
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return errAuthority
	}
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return errOtherName
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return errCert
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok && dns.IsNotFound {
		return errName
	}
	if slow, ok := errors.AsType[net.Error](err); ok && slow.Timeout() || errors.Is(err, context.DeadlineExceeded) {
		return errSlow
	}
	switch {
	case errors.Is(err, http.ErrSchemeMismatch):
		return errPlain
	case errors.Is(err, syscall.ECONNREFUSED):
		return errClosed
	}
	return errSilent
}
