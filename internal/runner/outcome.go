package runner

import (
	"errors"
	"fmt"
	"net"
	"net/http"
)

// requestFailure explains a request that got no answer. Only one that never connected
// certainly did nothing.
func requestFailure(req *http.Request, service, check string, err error) error {
	if dial, ok := errors.AsType[*net.OpError](err); ok && dial.Op == "dial" {
		if req.Method != http.MethodGet {
			return fmt.Errorf("the action didn't run because the runner couldn't connect to %s: %w", service, err)
		}
		return fmt.Errorf("cannot reach %s: %w", service, err)
	}
	if req.Context().Err() != nil {
		if req.Method == http.MethodGet {
			return cutShort(req.Context())
		}
		return fmt.Errorf("%w. Check with %s", interrupted(req.Context()), check)
	}
	return fmt.Errorf("no answer from %s: %w%s", service, err, checkOutcome(req.Method, 0, check))
}

// checkOutcome is what to add about an action that may have happened. A status below 500
// means it was refused, and 0 that there was no answer.
func checkOutcome(method string, status int, check string) string {
	if method == http.MethodGet || status != 0 && status < 500 {
		return ""
	}
	return ". It may have taken effect. Check with " + check + " before repeating it"
}
