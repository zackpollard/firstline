package domain

import "testing"

func TestQuotes(t *testing.T) {
	const text = "Don’t worry about it,\n  this is just a **drill**. I stopped the container myself."
	for words, want := range map[string]bool{
		"don't worry about it, this is just a **drill**": true,
		"  THIS IS JUST A **DRILL**.  ":                  true,
		"“I stopped the container myself”":               true,
		text:                                             true,
		"I started the container myself":                 false,
		"just a real outage":                             false,
		"drill":                                          false, // out of context
		"":                                               false,
		"  … ":                                           false,
	} {
		if Quotes(text, words) != want {
			t.Errorf("%q: want %v", words, want)
		}
	}
	if !Quotes("Test!", "test") || Quotes("", "") {
		t.Error("a short text has to be quoted whole, and an empty one says nothing")
	}
}
