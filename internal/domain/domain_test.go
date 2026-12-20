package domain

import (
	"reflect"
	"testing"
)

func TestUpstreamAndCycles(t *testing.T) {
	deps := map[string][]string{"photos": {"db", "host"}, "db": {"host"}, "host": {"power"}}
	if got := Upstream(deps, "photos"); !reflect.DeepEqual(got, []string{"db", "host", "power"}) {
		t.Fatal(got)
	}
	if DependsOnItself(deps, "photos") {
		t.Fatal("no cycle here")
	}
	deps["power"] = []string{"db"}
	if !DependsOnItself(deps, "db") || DependsOnItself(deps, "photos") {
		t.Fatal("db is in a cycle, photos only leads to one")
	}
	if got := Upstream(deps, "db"); !reflect.DeepEqual(got, []string{"host", "power"}) {
		t.Fatalf("a cycle must not loop or include the start: %v", got)
	}
}

func TestOrdering(t *testing.T) {
	if WorstStatus() != StatusOperational || WorstStatus(StatusMaintenance, StatusOutage, StatusDegraded) != StatusOutage || !StatusDegraded.Worse(StatusMaintenance) {
		t.Fatal("status order")
	}
	if !SeverityCritical.AtLeast(SeverityMajor) || SeverityMinor.AtLeast(SeverityMajor) || Severity("never").Valid() {
		t.Fatal("severity order")
	}
	if !RoleAdmin.Can(RoleResponder) || RoleViewer.Can(RoleResponder) || Role("").Can(RoleViewer) {
		t.Fatal("role order")
	}
}
