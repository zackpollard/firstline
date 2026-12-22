package runnerproto

import "github.com/zackpollard/firstline/internal/domain"

const (
	// Monitors is among a runner's tools when it takes probes, though nobody can call it. Only
	// such a runner gets a TypeProbe message, because others hang up on a type they don't know.
	Monitors   = "monitors"
	TypeProbe  = "probe"  // carries a Call with a Probe as its arguments
	TypeProbed = "probed" // carries a Result with a domain.ProbeResult as its output
)

// Probe asks for one look at a monitor's address.
type Probe struct {
	Kind           domain.MonitorKind   `json:"kind"`
	Config         domain.MonitorConfig `json:"config"`
	TimeoutSeconds int                  `json:"timeoutSeconds"`
}
