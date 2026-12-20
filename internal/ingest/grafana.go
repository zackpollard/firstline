package ingest

import (
	"encoding/json"
	"net/http"

	"github.com/zackpollard/firstline/internal/domain"
)

func grafana(body []byte, _ http.Header, _ json.RawMessage) ([]domain.Signal, error) {
	return group(body, true)
}
