package domain

import "encoding/json"

// SuggestRule is the tool that suggests a policy rule. ArgMade is what Firstline adds to such a call:
// the rule as it's stored, and what people were asked before. Only the suggestion itself shows it.
const (
	SuggestRule = "suggest_rule"
	ArgMade     = "_made"
)

// SplitMade takes what Firstline added to a suggestion out of its arguments.
func SplitMade(args json.RawMessage) (own, made json.RawMessage) {
	var all map[string]json.RawMessage
	if json.Unmarshal(args, &all) != nil || all[ArgMade] == nil {
		return args, nil
	}
	made = all[ArgMade]
	delete(all, ArgMade)
	own, _ = json.Marshal(all)
	return own, made
}
