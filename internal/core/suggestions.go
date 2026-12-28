package core

import (
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type SuggestionState string

const (
	SuggestionOpen     SuggestionState = "open"
	SuggestionApproved SuggestionState = "approved"
	SuggestionDeclined SuggestionState = "declined"
	SuggestionExpired  SuggestionState = "expired"
)

// SuggestedRule is a standing rule that the responder would like to have. It does nothing until an
// admin approves it.
type SuggestedRule struct {
	ID             string            `json:"id" doc:"The call that suggested it"`
	IncidentID     string            `json:"incidentId"`
	IncidentNumber int64             `json:"incidentNumber"`
	State          SuggestionState   `json:"state" enum:"open,approved,declined,expired"`
	Client         string            `json:"client,omitempty" doc:"The API client that suggested it, if it wasn't Firstline's own responder"`
	Rule           domain.PolicyRule `json:"rule" doc:"What was suggested, or what was approved in the end"`
	Words          string            `json:"words" doc:"What the rule allows, made from the rule alone"`
	Blanks         []RuleBlank       `json:"blanks" doc:"The parts of it that can differ from call to call"`
	Claims         RuleClaims        `json:"claims"`
	Asked          AskedBefore       `json:"asked"`
	Place          *RulePlace        `json:"place,omitempty" doc:"Where it would go in the list. Only while it's open."`
	Warnings       []string          `json:"warnings"`
	Managed        bool              `json:"managed" doc:"The rules come from files, so it has to be added there"`
	SuggestedAt    time.Time         `json:"suggestedAt"`
	Until          time.Time         `json:"until" doc:"When it ends if nobody answers"`
	Version        string            `json:"version,omitempty" doc:"Send it when approving, so that what's approved is what was shown"`
	RuleID         string            `json:"ruleId,omitempty" doc:"The rule that came of it"`
	RuleNow        string            `json:"ruleNow,omitempty" enum:"changed,off,gone" doc:"What became of the approved rule, if it isn't the same any more"`
	Edited         bool              `json:"edited,omitempty" doc:"An admin changed it before approving"`
	Why            string            `json:"why,omitempty" doc:"Why it was declined"`
	DecidedBy      string            `json:"decidedBy,omitempty"`
	DecidedAt      *time.Time        `json:"decidedAt,omitempty"`
	DecidedVia     string            `json:"decidedVia,omitempty"`
}

// ShownVersion is the part of a version that only changes with what people are shown.
func ShownVersion(version string) string {
	shown, _, _ := strings.Cut(version, ".")
	return shown
}

type RuleBlank struct {
	Name  string `json:"name"`
	Words string `json:"words"`
}

// RuleClaims are the responder's own words. Nobody checked them.
type RuleClaims struct {
	Needed string `json:"needed,omitempty" doc:"What it needed this time"`
	Also   string `json:"also,omitempty" doc:"What else the rule would allow"`
	Why    string `json:"why,omitempty"`
}

// AskedBefore is how often people were asked for what the rule would allow. It was counted when the rule
// was suggested.
type AskedBefore struct {
	Needed     []AskedCall `json:"needed" doc:"What its own incident had to ask for, latest first, three at most"`
	Examples   []AskedCall `json:"examples" doc:"The latest three in 30 days"`
	Times      int         `json:"times" doc:"How often in 30 days"`
	Approved   int         `json:"approved"`
	Declined   int         `json:"declined"`
	Unanswered int         `json:"unanswered"`
}

type AskedCall struct {
	CallID         string    `json:"callId"`
	IncidentNumber int64     `json:"incidentNumber"`
	At             time.Time `json:"at"`
	Words          string    `json:"words"`
	Answer         string    `json:"answer" enum:"approved,declined,unanswered,waiting"`
	By             string    `json:"by,omitempty"`
}

type RulePlace struct {
	Position   int       `json:"position" doc:"Its place in the list, from 0"`
	Above      []RuleRef `json:"above" doc:"The rules whose answer it changes, for exactly what it allows. It goes directly above the first. None means that nothing but the built-in answer changes."`
	StaysAbove []RuleRef `json:"staysAbove" doc:"Rules that go on deciding about a part of it first"`
	Problem    string    `json:"problem,omitempty" doc:"Why there's no place for it now"`
}

type RuleRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Position int    `json:"position"`
}

// SuggestionQuery picks suggested rules by their incident, and only those that wait for an answer.
type SuggestionQuery struct {
	IncidentID string
	Open       bool
}

// SuggestionAnswer is what an admin says to a suggested rule.
type SuggestionAnswer struct {
	Approve bool
	Version string             // of the suggestion as it was shown
	Rule    *domain.PolicyRule // the admin's own form of it
	Reason  string             // why not
	Via     string             // the chat it came through
}
