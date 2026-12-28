package api

import (
	"context"
	"net/http"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

type approveRuleBody struct {
	Version string    `json:"version" minLength:"1" maxLength:"128" doc:"The suggestion's version. If anything that was shown has changed since, it's 409."`
	Rule    *ruleBody `json:"rule,omitempty" doc:"The rule as you'd rather have it. It has to allow, and to name each of its tools."`
}

type declineRuleBody struct {
	Reason string `json:"reason,omitempty" maxLength:"500" doc:"The responder reads it, and doesn't suggest the same rule for 90 days"`
}

func (a *API) registerSuggestions() {
	handle(a, domain.RoleViewer, tagPolicy, http.MethodGet, "/suggested-rules", "listSuggestedRules", "Rules the responder would like to have: open ones, those answered in 90 days, and any whose rule is still there", func(ctx context.Context, _ *None) ([]core.SuggestedRule, error) {
		return a.Tools.Suggestions(ctx, core.SuggestionQuery{})
	})
	handle(a, domain.RoleAdmin, tagPolicy, http.MethodPost, "/suggested-rules/{id}/preview", "previewSuggestedRule", "See where a suggested rule would go with your changes, and what to look out for. Nothing is saved.", func(ctx context.Context, in *ByIDSent[ruleBody]) (*core.SuggestedRule, error) {
		return a.Tools.PreviewSuggestion(ctx, in.ID, in.Body.rule())
	})
	answer := func(ctx context.Context, id string, v core.SuggestionAnswer) (*core.SuggestedRule, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		return a.Tools.AnswerSuggestion(ctx, u.ID, id, v)
	}
	handle(a, domain.RoleAdmin, tagPolicy, http.MethodPost, "/suggested-rules/{id}/approve", "approveSuggestedRule", "Add a suggested rule to the list", func(ctx context.Context, in *ByIDSent[approveRuleBody]) (*core.SuggestedRule, error) {
		v := core.SuggestionAnswer{Approve: true, Version: in.Body.Version}
		if in.Body.Rule != nil {
			rule := in.Body.Rule.rule()
			v.Rule = &rule
		}
		return answer(ctx, in.ID, v)
	})
	handle(a, domain.RoleAdmin, tagPolicy, http.MethodPost, "/suggested-rules/{id}/decline", "declineSuggestedRule", "Say no to a suggested rule", func(ctx context.Context, in *ByIDSent[declineRuleBody]) (*core.SuggestedRule, error) {
		return answer(ctx, in.ID, core.SuggestionAnswer{Reason: in.Body.Reason})
	})
}
