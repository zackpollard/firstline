package ingest

import "github.com/zackpollard/firstline/internal/domain"

// ValidateSource checks a source from a config file by the console's rules.
func ValidateSource(src domain.Source) error { return validateSource(src) }
