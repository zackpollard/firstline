package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/passkey"
)

func (s *Service) mustSign(ctx context.Context, userID string) (bool, error) {
	return s.Store.MustSign(ctx, userID, passkey.At(s.PublicURL).Domain)
}

// signedApproval makes sure that a person who confirms with a passkey has agreed to all of this decision:
// what would run, their comment and every pattern of a standing approval. It's nil for everybody else.
func (s *Service) signedApproval(ctx context.Context, user domain.User, call domain.ToolCall, comment string, signed *core.Signed, grant *domain.Grant) (*core.Signed, error) {
	if must, err := s.mustSign(ctx, user.ID); err != nil || !must {
		return nil, err
	}
	shown, err := s.Store.ApprovalAction(ctx, call)
	if err != nil {
		return nil, err
	}
	action := "approve " + call.ID + ", once\n" + shown
	if grant != nil {
		action = "approve " + call.ID + ", and for the rest of this incident when:\n" + patternLines(*grant) + "\n" + shown
	}
	if comment != "" {
		action += "\nWith this comment:" + barred(comment)
	}
	return agreed(user.ID, signed, action, shown)
}

// signedRun does the same for a call that somebody runs themselves, where the rules would ask. The call is
// recorded by now, because that's what ties it to one version of a script, a server or a store, which is
// what bound says. Its ID isn't in there or in the text: the next try gets another one.
func (s *Service) signedRun(call domain.ToolCall, incident *domain.Incident, runner, bound string, signed *core.Signed) (*core.Signed, error) {
	var args struct {
		Version string `json:"_version"`
	}
	if isRequest(call.Tool) { // for any other tool it's an argument like the rest, and in the text
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return nil, err
		}
	}
	action, shown := "run outside of an incident", call.ApprovalAction(runner)
	if incident != nil {
		action = fmt.Sprintf("run for incident #%d (%s)", incident.Number, incident.ID)
	}
	action += "\n" + shown
	if call.Reason != "" {
		action += "\nFor this reason:" + barred(call.Reason)
	}
	return agreed(call.Actor.ID, signed, action+"\nversion "+id.Hash(strings.Join([]string{deref(call.RunnerID), bound, args.Version}, "\n")), shown)
}

// agreed compares what somebody signed with what they'd have to. Agreeing to a request to the API, which has
// a hash of its own, is something else.
func agreed(userID string, signed *core.Signed, action, shown string) (*core.Signed, error) {
	if signed == nil || signed.UserID != userID || signed.Input != "" || signed.Action != action {
		return nil, &core.NeedsPasskey{Action: action, Shown: shown}
	}
	return signed, nil
}

// barred puts what a person wrote behind bars, so none of it looks like Firstline's own words.
func barred(text string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		b.WriteString("\n│ " + visible(line))
	}
	return b.String()
}

// auditSigned keeps all that it takes to check the signature later, without Firstline.
func (s *Service) auditSigned(ctx context.Context, call domain.ToolCall, v *core.Signed) error {
	return s.Store.AppendAudit(ctx, domain.UserActor(v.UserID), "approval.signed", "toolcall", call.ID, call.Tool, map[string]any{
		"passkey": v.Passkey.Name, "publicKey": v.Passkey.PublicKey, "statement": v.Statement,
		"clientData": v.ClientData, "authData": v.AuthData, "signature": v.Signature,
	})
}
