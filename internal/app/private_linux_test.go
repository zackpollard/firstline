package app

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// Another process of the same user, as a plugin's is, reads neither what the server was started with
// nor what it has in memory.
func TestNobodyReadsTheServersMemory(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	files := "/proc/" + strconv.Itoa(os.Getpid())
	read := func(name string) (string, error) {
		out, err := exec.CommandContext(t.Context(), "head", "-c", "100", files+name).CombinedOutput() //nolint:gosec // a fixed name
		return string(out), err
	}
	a, err := New(t.Context(), settings(t, nil), quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, name := range []string{"/environ", "/mem"} {
		if out, err := read(name); err == nil || !strings.Contains(out, "Permission denied") {
			t.Errorf("another process reads %s: %v", name, err)
		}
	}
}
