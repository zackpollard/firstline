package policy

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

const (
	whyGrant  = "A person already allowed calls like this for the rest of the incident."
	whyFailed = "This just ran and didn't help, so a person has to approve doing it again."
)

// plainTarget is a value that's safe to repeat in a sentence. The model chose it, and
// people read the sentence, so anything unusual is left out.
var plainTarget = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@:-]{0,79}$`)

func whyRule(r domain.PolicyRule, effect domain.Effect, req core.PolicyRequest) string {
	if reason := strings.TrimSpace(r.Reason); reason != "" {
		return sentence(reason)
	}
	switch effect {
	case domain.EffectAllow:
		return fmt.Sprintf("The rule “%s” allows %s.", r.Name, what(req))
	case domain.EffectAsk:
		return fmt.Sprintf("The rule “%s” needs a person to approve %s.", r.Name, what(req))
	default:
		return fmt.Sprintf("The rule “%s” doesn't allow %s.", r.Name, what(req))
	}
}

// whyPinned names the rule even if it has a reason, because this is the record of who said yes.
func whyPinned(r domain.PolicyRule, req core.PolicyRequest) string {
	return fmt.Sprintf("The rule “%s” allows %s without asking.", r.Name, what(req))
}

func whyStray(r domain.PolicyRule, c string) string {
	if c == "\n" || c == "\r" {
		c = "a line break"
	} else {
		c = "“" + c + "”"
	}
	return fmt.Sprintf("The command has %s in it, which the rule “%s” doesn't spell out, so a person has to approve it.", c, r.Name)
}

func whyNoRule(effect domain.Effect, req core.PolicyRequest) string {
	if effect == domain.EffectAsk {
		return fmt.Sprintf("No rule covers %s, so a person has to approve it.", what(req))
	}
	if req.Tool.Class == domain.ClassPlatform {
		return "No rule covers this, and keeping the incident's records is allowed unless one does."
	}
	return "No rule covers this, and tools that only read are allowed unless one does."
}

func whyBroken(r domain.PolicyRule) string {
	return fmt.Sprintf("The rule “%s” can't be read, so nothing that reaches it is allowed until an admin fixes it.", r.Name)
}

func whyLimit(req core.PolicyRequest, ran int) string {
	req.Target = limitTarget(req, req.Target)
	return fmt.Sprintf("%s has already run %s in this incident, so it needs approval now.", what(req), times(ran))
}

func whyRuleLimit(r domain.PolicyRule, ran int) string {
	return fmt.Sprintf("The rule “%s” has already been used %s in this incident, so this needs approval now.", r.Name, times(ran))
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

func whyObserve(req core.PolicyRequest) string {
	if req.Incident != nil && req.Incident.OwnerKind == domain.OwnerUser {
		return "A person has taken this incident, so they approve every action first."
	}
	return "The responder is in observe mode, so a person approves every action first."
}

// what names the call: "docker_restart of photos on web-1".
func what(req core.PolicyRequest) string {
	s := req.Tool.Name
	if plainTarget.MatchString(req.Target) {
		s += " of " + req.Target
	}
	if req.RunnerName != "" {
		s += " on " + req.RunnerName
	}
	return s
}

func sentence(s string) string {
	if strings.HasSuffix(s, ".") || strings.HasSuffix(s, "!") || strings.HasSuffix(s, "?") {
		return s
	}
	return s + "."
}
