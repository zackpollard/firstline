package domain

import (
	"strings"
	"testing"
)

func TestProblemMonitorID(t *testing.T) {
	m := Monitor{ID: "mon_01jzk3f8w7g6h5j4k3m2n1p0q", Name: "Library health"}
	// A problem's own key round-trips through the monitor it belongs to.
	for _, key := range []string{"9f2c4a71e0b3d585", MoreKey} {
		id, ok := ProblemMonitorID(m.ProblemKey(key))
		if !ok || id != m.ID {
			t.Errorf("ProblemMonitorID(%q) = %q, %v", m.ProblemKey(key), id, ok)
		}
	}
	// Keys that only look like a problem's aren't one.
	for _, key := range []string{
		"", m.ID, // the monitor's own check
		m.ID + ":certificate",                           // its certificate's
		m.ID + ":problem",                               // no key after the suffix
		m.ID + ":problem:",                              // an empty key
		m.ID + ":problems:9f2c4a71e0b3d585",             // the suffix only looks the same
		m.ID + ":problem:xyz",                           // not 16 hex characters
		m.ID + ":problem:9F2C4A71E0B3D585",              // upper case is never written
		m.ID + ":problem:9f2c4a71e0b3d5851",             // too long
		m.ID + ":problem:9f2c4a71e0b3d585:problem:more", // a key inside the key
		":problem:9f2c4a71e0b3d585",                     // no monitor
		"monitors:unchecked",
		"run_01jzk3f8w7g6h5j4k3m2n1p0q:connection",
	} {
		if id, ok := ProblemMonitorID(key); ok {
			t.Errorf("ProblemMonitorID(%q) = %q, true; only looks like a problem's", key, id)
		}
	}
}

// A name like "Library tokens" joins its problem with an en dash, which the masking of
// secrets doesn't read as a setting and its value: what a provider does with such a name
// is tested where the note is built, in internal/paging/channels.
func TestANameLikeLibraryTokensDoesntHideWords(t *testing.T) {
	for _, name := range []string{"Library tokens", "Mail passwords"} {
		m := Monitor{ID: "mon_01jzk3f8w7g6h5j4k3m2n1p0q", Name: name}
		problem := m.ProblemName("The session expired")
		if !strings.HasPrefix(problem, name+NameSeparator) {
			t.Errorf("ProblemName(%q) = %q, want the en dash separator", name, problem)
		}
		more := m.MoreProblemsName()
		if !strings.HasPrefix(more, name+NameSeparator) {
			t.Errorf("MoreProblemsName(%q) = %q, want the en dash separator", name, more)
		}
	}
}

// A webhook's check with a key that looks like a problem's isn't one: only Firstline's own
// checks are an app's problems.
func TestAChecksProblemMonitorIDLooksAtTheSource(t *testing.T) {
	m := Monitor{ID: "mon_01jzk3f8w7g6h5j4k3m2n1p0q", Name: "Library health"}
	key := m.ProblemKey("9f2c4a71e0b3d585")
	// Firstline's own check with a problem's key is a problem.
	own := Check{SourceID: BuiltinSourceID, ExternalKey: key}
	if id, ok := own.ProblemMonitorID(); !ok || id != m.ID {
		t.Errorf("own check: ProblemMonitorID() = %q, %v", id, ok)
	}
	// A webhook's check with the same key isn't.
	webhook := Check{SourceID: "src_webhook", ExternalKey: key}
	if id, ok := webhook.ProblemMonitorID(); ok {
		t.Errorf("webhook check: ProblemMonitorID() = %q, true", id)
	}
}
