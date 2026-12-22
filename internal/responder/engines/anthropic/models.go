package anthropic

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

// explain turns a failed request into an error people and the orchestrator can act
// on. The SDK has already retried what was worth retrying.
func explain(err error, model string, resumed bool) error {
	failed, ok := errors.AsType[*sdk.Error](err)
	if !ok {
		return engines.Failed(engines.FailureOverloaded, "Anthropic's API can't be reached: "+redact.Secrets(err.Error()))
	}
	said := redact.Secrets(failed.Message)
	if failed.Type() == "billing_error" || strings.HasSuffix(failed.Details.ErrorCode, "spend_limit_reached") {
		return engines.Failed(engines.FailurePlanLimit, "Anthropic refused the request over billing: "+said)
	}
	switch status := failed.StatusCode; {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return engines.Failed(engines.FailureSignedOut, "Anthropic refused the API key: "+said)
	case status == http.StatusNotFound:
		return engines.Failed(engines.FailureModel, fmt.Sprintf("Anthropic has no model called %q, or this API key can't use it.", model))
	case status == http.StatusTooManyRequests:
		return engines.Failed(engines.FailureOverloaded, "Anthropic is limiting requests: "+said)
	case status >= http.StatusInternalServerError:
		return engines.Failed(engines.FailureOverloaded, "Anthropic's API is having problems: "+said)
	case status == http.StatusRequestEntityTooLarge, resumed:
		// Whatever is wrong with the request, sending this conversation again won't fix it.
		return engines.Failed(engines.FailureContext, "The API no longer accepts this conversation: "+said)
	default:
		return engines.Failed(engines.FailureOther, "Anthropic refused the request: "+said)
	}
}
