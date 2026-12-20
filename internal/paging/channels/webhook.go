package channels

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/zackpollard/firstline/internal/clock"
)

type Webhook struct {
	Client      *http.Client
	Clock       clock.Clock
	URL, Secret string
}

func (w Webhook) Send(ctx context.Context, m Message) (Result, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return Result{}, err
	}
	timestamp := strconv.FormatInt(w.Clock.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(w.Secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(b)
	headers := map[string]string{"X-Firstline-Timestamp": timestamp, "X-Firstline-Signature": "sha256=" + hex.EncodeToString(mac.Sum(nil))}
	return Result{}, request(ctx, w.Client, http.MethodPost, w.URL, "application/json", b, headers, nil)
}
