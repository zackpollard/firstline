package paging

import (
	"encoding/json"

	"github.com/zackpollard/firstline/internal/domain"
)

// ValidateChannel checks a channel from a config file by the console's rules. It returns
// the summary shown in place of its settings.
func ValidateChannel(kind domain.ChannelKind, config json.RawMessage) (string, error) {
	return (&Service{}).Channels().validate(kind, config)
}
