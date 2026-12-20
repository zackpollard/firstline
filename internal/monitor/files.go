package monitor

import "github.com/zackpollard/firstline/internal/domain"

// Validate checks a monitor from a config file by the console's rules and fills in defaults.
func Validate(m *domain.Monitor) error { return validate(m) }
