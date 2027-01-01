package firstline

import (
	"os"
	"strings"
	"testing"
)

// The code in the readme is the example, which is built and tested.
func TestReadme(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Connection refused", "Netdev not set", "web.Transport{}"} {
		if !strings.Contains(string(readme), text) {
			t.Errorf("README.md is missing %q", text)
		}
	}
	for _, name := range []string{"main.go", "main_test.go"} {
		code, err := os.ReadFile("examples/lockers/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(readme), "```go\n"+string(code)+"```\n") {
			t.Errorf("README.md doesn't have %s as it is", name)
		}
	}
}
