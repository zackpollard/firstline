package limit

import (
	"testing"
	"time"
)

func TestCounter(t *testing.T) {
	c := Counter{Every: time.Minute}
	now := time.Date(2026, 12, 24, 3, 0, 40, 0, time.UTC)
	for n := range 3 {
		if c.Allow(now, "a", 2) != (n < 2) {
			t.Fatal("wrong after", n)
		}
	}
	if !c.Allow(now, "b", 2) {
		t.Fatal("one took the place of another")
	}
	if left := c.Left(now); left != 20*time.Second || !c.Allow(now.Add(left), "a", 1) {
		t.Fatal("it doesn't begin again after", left)
	}
}
