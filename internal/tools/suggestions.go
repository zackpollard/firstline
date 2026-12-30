package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

const longestDecline = 500

// suggestsRules reports whether a caller can suggest a rule. People write theirs on the Policy page.
func suggestsRules(c core.ToolCaller) bool { return c.Actor.Kind != domain.ActorUser }

// Suggestions returns suggested rules, latest first. If none are picked it's all that are open, were
// answered lately, or became a rule that's still there.
func (s *Service) Suggestions(ctx context.Context, q core.SuggestionQuery) ([]core.SuggestedRule, error) {
	list := []core.SuggestedRule{}
	rows, err := s.Store.Suggestions(ctx, store.SuggestionFilter{IncidentID: q.IncidentID, Open: q.Open})
	if err != nil || len(rows) == 0 {
		return list, err
	}
	b, err := s.background(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		v, err := see(row, b)
		if err != nil {
			s.Log.Error("a suggested rule can't be read, so it isn't shown", "call", row.ID, "error", err)
			continue
		}
		there := slices.ContainsFunc(b.rules, func(r domain.PolicyRule) bool { return r.ID == v.RuleID })
		recent := v.DecidedAt != nil && b.now.Sub(*v.DecidedAt) < declinedTime
		if q.IncidentID != "" || v.State == core.SuggestionOpen || recent || there {
			list = append(list, v)
		}
	}
	return list, nil
}

// see is a suggestion as people are shown it, with everything that depends on the rules worked out from
// what they are now.
func see(row store.Suggestion, b background) (v core.SuggestedRule, err error) {
	var m made
	if err := json.Unmarshal(row.Made, &m); err != nil {
		return v, err
	}
	var said verdict
	if len(row.Answer) > 0 {
		if err := json.Unmarshal(row.Answer, &said); err != nil {
			return v, err
		}
	}
	var claims core.RuleClaims
	if err := json.Unmarshal(row.Args, &claims); err != nil {
		return v, err
	}
	v = core.SuggestedRule{ID: row.ID, IncidentID: row.IncidentID, IncidentNumber: row.Number, Rule: m.Rule, Claims: claims, Asked: m.Asked, SuggestedAt: row.At, Until: row.Until,
		State: said.Answer, Managed: b.managed(), DecidedBy: row.DecidedBy, DecidedAt: row.DecidedAt, DecidedVia: row.DecidedVia, RuleID: said.RuleID, Edited: said.Edited, Why: said.Why, Warnings: []string{}}
	switch {
	case row.Open(b.now):
		v.State = core.SuggestionOpen
		spot := place(m, b)
		v.Place, v.Warnings, v.Version = placeOf(spot, b.rules), warnings(m, b), versionOf(row.ID, m, spot, b)
	case v.State == "":
		v.State = core.SuggestionExpired
	case said.As != nil:
		v.Rule = *said.As
		switch i := slices.IndexFunc(b.rules, func(r domain.PolicyRule) bool { return r.ID == said.RuleID }); {
		case i < 0:
			v.RuleNow = "gone"
		case !b.rules[i].Enabled:
			v.RuleNow = "off"
		case !b.rules[i].Says(v.Rule):
			v.RuleNow = "changed"
		}
	}
	if row.By.Kind == domain.ActorToken {
		i := slices.IndexFunc(b.clients, func(t domain.APIToken) bool { return t.ID == row.By.ID })
		if v.Client = "a former API client"; i >= 0 {
			v.Client = b.clients[i].Name
		}
	}
	v.Words, v.Blanks = words.Rule(v.Rule), blanksIn(v.Rule)
	return v, nil
}

func place(m made, b background) policy.Spot {
	return policy.Place(m.Rule, subjects(m.Tools, m.Rule, b.runners), b.rules)
}

func placeOf(spot policy.Spot, rules []domain.PolicyRule) *core.RulePlace {
	refs := func(picked []domain.PolicyRule) []core.RuleRef {
		list := []core.RuleRef{}
		for _, r := range picked {
			list = append(list, core.RuleRef{ID: r.ID, Name: r.Name, Position: slices.IndexFunc(rules, func(o domain.PolicyRule) bool { return o.ID == r.ID })})
		}
		return list
	}
	return &core.RulePlace{Position: spot.Position, Above: refs(spot.Changes), StaysAbove: refs(spot.Stays), Problem: misplaced(spot)}
}

// versionOf has two parts. The first is over all that the card says about a suggestion: the rule, the
// rules whose answer it changes, those that stay above it, and the warnings. The second is over the whole list, because
// to whoever changes the suggestion first, any other rule can matter. When a rule was saved makes no difference.
func versionOf(callID string, m made, spot policy.Spot, b background) string {
	plain := func(list ...domain.PolicyRule) []domain.PolicyRule {
		list = slices.Clone(list)
		for i := range list {
			list[i].Position, list[i].CreatedAt, list[i].UpdatedAt = 0, time.Time{}, time.Time{}
		}
		return list
	}
	hash := func(v ...any) string {
		raw, _ := json.Marshal(v)
		return id.Hash(string(raw))[:32]
	}
	var by []domain.PolicyRule
	if spot.By != nil {
		by = plain(*spot.By)
	}
	return hash(callID, plain(m.Rule), plain(spot.Changes...), plain(spot.Stays...), spot.Problem, by, warnings(m, b)) + "." + hash(plain(b.rules...))
}

func blanksIn(rule domain.PolicyRule) []core.RuleBlank {
	list := []core.RuleBlank{}
	for _, b := range policy.Blanks {
		for _, pattern := range rule.Args {
			values, _ := policy.Templates(pattern)
			if strings.Contains(strings.Join(values, " "), b.Name) {
				list = append(list, core.RuleBlank{Name: b.Name, Words: b.Words})
				break
			}
		}
	}
	return list
}

// warnings say what's easy to miss about a rule.
func warnings(m made, b background) []string {
	list := []string{}
	values, _ := policy.Templates(m.Rule.Args["command"])
	unknown := slices.IndexFunc(values, func(v string) bool {
		_, _, data := policy.Program(v)
		return !data && policy.HasBlank(v)
	})
	if file := secretFile(m.Rule); file != "" {
		list = append(list, "This also covers files that hold passwords or keys, such as "+file+".")
	}
	if unknown >= 0 {
		name, _, _ := policy.Program(values[unknown])
		list = append(list, "Firstline doesn't know what "+name+" does with the text in a blank. Some programs run what they're given.")
	}
	if m.Rule.Tools[0] == propose {
		list = append(list, "It would merge its own edits to these files without anybody reading them.")
	}
	if slices.ContainsFunc(m.Tools, func(t ruleTool) bool {
		return t.Class == domain.ClassDangerous && !domain.IsCommand(t.Name)
	}) {
		list = append(list, "This tool is marked as dangerous.")
	}
	if open := m.Tools[0].Any; len(open) > 0 {
		list = append(list, "These arguments can be anything: "+strings.Join(open, ", ")+".")
	}
	if slices.Contains(m.Rule.Runners, "*") {
		list = append(list, "It also counts for hosts that are connected later.")
	}
	if b.mode == domain.ModeObserve {
		list = append(list, "The responder is in observe mode, so it still asks before every action.")
	}
	return list
}

// secretFiles are examples of what a path with a blank can reach.
var secretFiles = []string{"/etc/shadow", "/etc/ssh/ssh_host_ed25519_key", "/etc/ssl/private/key.pem", "/proc/1/environ", "/run/secrets/password"}

var space = regexp.MustCompile(`\s+`)

func secretFile(rule domain.PolicyRule) string {
	for _, name := range slices.Sorted(maps.Keys(rule.Args)) {
		values, ok := policy.Templates(rule.Args[name])
		if !ok {
			continue
		}
		for _, value := range values {
			if _, namesOnly, _ := policy.Program(value); name == "command" && namesOnly {
				continue
			}
			for _, word := range space.Split(value, -1) {
				if _, path, option := strings.Cut(word, "="); option {
					word = path
				}
				if !strings.HasPrefix(word, "/") && !strings.HasPrefix(word, "{path}") {
					continue
				}
				pattern, err := policy.Expand("word", []string{word})
				if err != nil {
					continue
				}
				re, err := domain.WholeMatch(pattern)
				if err != nil {
					continue
				}
				if i := slices.IndexFunc(secretFiles, re.MatchString); i >= 0 {
					return secretFiles[i]
				}
			}
		}
	}
	return ""
}

// PreviewSuggestion shows an open suggestion as it would be with an admin's changes: where that rule goes
// now, and what to look out for. Its version is good for approving exactly that.
func (s *Service) PreviewSuggestion(ctx context.Context, callID string, rule domain.PolicyRule) (*core.SuggestedRule, error) {
	row, m, err := s.changedTo(ctx, callID, &rule)
	if err != nil {
		return nil, err
	}
	b, err := s.background(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.stillOpen(ctx, row, b.now); err != nil {
		return nil, err
	}
	v, err := see(row, b)
	if err != nil {
		return nil, err
	}
	v.Edited = !rule.Says(v.Rule)
	v.Rule, v.Words, v.Blanks = rule, words.Rule(rule), blanksIn(rule)
	v.Place, v.Warnings = placeOf(place(m, b), b.rules), warnings(m, b)
	return &v, nil
}

// changedTo finds the tools of the rule that an admin would rather have.
func (s *Service) changedTo(ctx context.Context, callID string, rule *domain.PolicyRule) (row store.Suggestion, m made, err error) {
	if row, err = s.Store.Suggestion(ctx, callID); err != nil {
		return row, m, err
	}
	if err = json.Unmarshal(row.Made, &m); err != nil {
		return row, m, err
	}
	m.Rule = *rule
	m.Tools, err = s.toolsOf(ctx, rule, m.Tools)
	return row, m, err
}

// Answering --------------------------------------------------------------------

// AnswerSuggestion records what an admin says, and adds the rule if they approve it. What's approved is
// what they were shown: the version covers the rule and everything its place in the list depends on.
func (s *Service) AnswerSuggestion(ctx context.Context, userID, callID string, a core.SuggestionAnswer) (*core.SuggestedRule, error) {
	a.Reason = strings.Join(strings.Fields(plainText(a.Reason)), " ")
	if utf8.RuneCountInString(a.Reason) > longestDecline {
		return nil, domain.Invalid("reason", "is longer than %d characters", longestDecline)
	}
	var edited []ruleTool
	if a.Approve && a.Rule != nil {
		// Finding a tool can mean asking its server, so not while everybody waits for the lock.
		_, m, err := s.changedTo(ctx, callID, a.Rule)
		if err != nil {
			return nil, err
		}
		edited = m.Tools
	}
	var out core.SuggestedRule
	err := s.Store.RetryTx(ctx, func(ctx context.Context) error {
		if err := s.Store.LockConfigApply(ctx); err != nil {
			return err // like any edit of the rules, and before every other lock
		}
		user, err := s.admin(ctx, userID)
		if err != nil {
			return err
		}
		row, err := s.Store.Suggestion(ctx, callID)
		if err != nil {
			return err
		}
		b, err := s.background(ctx)
		if err != nil {
			return err
		}
		if err := s.stillOpen(ctx, row, b.now); err != nil {
			return err
		}
		var m made
		if err := json.Unmarshal(row.Made, &m); err != nil {
			return err
		}
		if a.Approve && a.Via != "" {
			// The console asked for it before it came here, as for every change of the rules. A chat can't.
			must, err := s.mustSign(ctx, user.ID)
			if err != nil {
				return err
			}
			if must {
				return &core.NeedsPasskey{Action: "add the rule " + domain.Quote(m.Rule.Name)}
			}
		}
		if a.Approve {
			err = s.addRule(ctx, user, row, m, edited, a, b)
		} else {
			err = s.declineRule(ctx, user, row, m, a)
		}
		if err != nil {
			return err
		}
		if row, err = s.Store.Suggestion(ctx, callID); err != nil {
			return err
		}
		if b, err = s.background(ctx); err != nil {
			return err
		}
		out, err = see(row, b)
		return err
	})
	var conflict *domain.ConflictError
	if errors.Is(err, domain.ErrConflict) && !errors.Is(err, domain.ErrManaged) && !errors.As(err, &conflict) {
		return nil, domain.Conflict("Somebody else answered this just now. Check what they said.")
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// admin checks that an ID belongs to somebody who may change the rules. An API token's ID isn't a user's.
func (s *Service) admin(ctx context.Context, userID string) (domain.User, error) {
	user, err := s.Store.User(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && (user.Disabled || user.Role != domain.RoleAdmin) {
		return user, fmt.Errorf("%w: only a signed-in admin can add or decline a rule", domain.ErrForbidden)
	}
	return user, err
}

func (s *Service) stillOpen(ctx context.Context, row store.Suggestion, now time.Time) error {
	if row.Open(now) {
		return nil
	}
	if len(row.Answer) == 0 {
		return domain.Conflict("This suggestion ended on %s, because nobody answered it.", day(row.Until))
	}
	var said verdict
	if err := json.Unmarshal(row.Answer, &said); err != nil {
		return err
	}
	name := row.DecidedBy
	if user, err := s.Store.User(ctx, row.DecidedBy); err == nil {
		name = cmp.Or(user.Name, name)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	return domain.Conflict("%s already %s this rule.", name, said.Answer)
}

func (s *Service) addRule(ctx context.Context, user domain.User, row store.Suggestion, m made, edited []ruleTool, a core.SuggestionAnswer, b background) error {
	if b.managed() {
		return domain.ErrManaged
	}
	version := versionOf(row.ID, m, place(m, b), b)
	if a.Rule == nil {
		a.Version, version = core.ShownVersion(a.Version), core.ShownVersion(version)
	}
	if a.Version != version {
		return domain.Conflict("The rules changed since this was shown. Look at it again before you approve it.")
	}
	suggestedRule := m.Rule
	if a.Rule != nil {
		m = made{Rule: *a.Rule, Tools: edited}
	}
	spot := place(m, b)
	if why := misplaced(spot); why != "" {
		return domain.Conflict("%s", why)
	}
	rules := slices.Insert(slices.Clone(b.rules), spot.Position, m.Rule)
	if err := s.Store.ReplacePolicyRules(ctx, rules); err != nil {
		return err
	}
	rule := rules[spot.Position]
	said := verdict{Answer: core.SuggestionApproved, RuleID: rule.ID, As: &rule, Edited: !rule.Says(suggestedRule)}
	where := placeOf(spot, b.rules)
	data := map[string]any{"rule": rule, "position": spot.Position, "above": where.Above, "suggestion": row.ID}
	if said.Edited {
		data["suggested"] = suggestedRule
	}
	if err := s.answered(ctx, user, row, said, a.Via, "rule.approve", rule.Name, data); err != nil {
		return err
	}
	if err := s.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", map[string]string{"kind": "policy"}); err != nil {
		return err
	}
	notice := whose(row, rule) + " was approved"
	if said.Edited {
		notice += ", with changes"
	}
	return s.hear(ctx, row, user, "Approved the rule “"+rule.Name+"”", words.Rule(rule)+".", notice+". It counts from now on.")
}

func (s *Service) declineRule(ctx context.Context, user domain.User, row store.Suggestion, m made, a core.SuggestionAnswer) error {
	said := verdict{Answer: core.SuggestionDeclined, Why: a.Reason}
	if err := s.answered(ctx, user, row, said, a.Via, "rule.decline", m.Rule.Name, map[string]any{"rule": m.Rule, "reason": a.Reason, "suggestion": row.ID}); err != nil {
		return err
	}
	notice := whose(row, m.Rule) + " was declined, so everything asks as before. Don't suggest it again."
	if a.Reason != "" {
		notice += " The admin says: " + a.Reason
	}
	return s.hear(ctx, row, user, "Declined the rule “"+m.Rule.Name+"”", a.Reason, notice)
}

func (s *Service) answered(ctx context.Context, user domain.User, row store.Suggestion, said verdict, via, action, name string, data map[string]any) error {
	if err := s.Store.AnswerSuggestion(ctx, row.ID, said, user.ID, via); err != nil {
		return err
	}
	return s.Store.AppendAudit(ctx, domain.UserActor(user.ID), action, "policy", said.RuleID, name, data)
}

// whose tells the responder which rule it is. That it was somebody else's suggestion is said with it.
func whose(row store.Suggestion, rule domain.PolicyRule) string {
	if row.By.Kind == domain.ActorToken {
		return "The rule “" + rule.Name + "”"
	}
	return "The rule you suggested"
}

// hear puts an answer on the timeline, and tells the responder if it's still at work there. It's never
// started for this.
func (s *Service) hear(ctx context.Context, row store.Suggestion, user domain.User, title, body, notice string) error {
	call, err := s.Store.ToolCall(ctx, row.ID)
	if err != nil {
		return err
	}
	if err := s.note(ctx, domain.UserActor(user.ID), call, domain.TimelineApproval, title, body); err != nil {
		return err
	}
	if _, err := s.Store.LiveRun(ctx, row.IncidentID); err == nil {
		if err := s.tell(ctx, call, user.ID, notice, "Answered by: "+user.Name+"\n"+title+"\n"+body); err != nil {
			return err
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	return s.changed(ctx, call)
}

// toolsOf looks up the tools of a rule that an admin changed before approving it. Those that were
// suggested are known, even if their host is off now.
func (s *Service) toolsOf(ctx context.Context, rule *domain.PolicyRule, known []ruleTool) (list []ruleTool, err error) {
	if rule.Effect != domain.EffectAllow || rule.AutonomousEffect != nil && *rule.AutonomousEffect != domain.EffectAllow || !rule.Enabled {
		return nil, domain.Invalid("effect", "approving a suggestion adds a rule that allows. For any other, use the list of rules")
	}
	if err := rule.Validate(); err != nil {
		return nil, err
	}
	if len(rule.Tools) == 0 {
		return nil, domain.Invalid("tools", "name at least one tool")
	}
	for _, name := range rule.Tools {
		if hasGlob(name) {
			return nil, domain.Invalid("tools", "name each tool, so that the right place can be found. For a rule with a wildcard, use the list of rules")
		}
		if i := slices.IndexFunc(known, func(t ruleTool) bool { return t.Name == name }); i >= 0 {
			list = append(list, known[i])
			continue
		}
		t, err := s.find(ctx, name, "")
		if err != nil {
			return nil, err
		}
		list = append(list, ruleTool{t.spec.Name, t.spec.Class, t.spec.TargetArg, len(t.runners) > 0 || t.request != nil && t.request.request.Runner != "", nil})
	}
	return list, nil
}
