// Command aws is a store with AWS's own library, which is as large as a module usually gets. CI measures
// with it how long compiling takes, and how much memory.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"example.com/modules/kit"
)

func main() {}

// transport sends the library's requests through Firstline.
type transport struct{}

func (transport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	headers := map[string]string{}
	for name := range r.Header {
		headers[name] = r.Header.Get(name)
	}
	a := kit.Fetch(r.Method, r.URL.String(), headers, body)
	if a.Problem != nil {
		return nil, errors.New(a.Problem.Text)
	}
	out := &http.Response{StatusCode: a.Status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(a.Body)), ContentLength: int64(len(a.Body)), Request: r}
	for name, value := range a.Headers {
		out.Header.Set(name, value)
	}
	return out, nil
}

func init() {
	kit.Run = func(c *kit.Call) (any, map[string]any) {
		var name string
		_ = json.Unmarshal(c.In, &name)
		text := func(name string) string { s, _ := c.Settings[name].(string); return s }
		client := secretsmanager.New(secretsmanager.Options{
			Region: "eu-west-1", BaseEndpoint: aws.String(text("address")), RetryMaxAttempts: 1, HTTPClient: &http.Client{Transport: transport{}},
			Credentials: credentials.NewStaticCredentialsProvider(text("id"), text("secret"), ""),
		})
		out, err := client.GetSecretValue(context.Background(), &secretsmanager.GetSecretValueInput{SecretId: &name})
		if err != nil {
			return nil, map[string]any{"problem": map[string]any{"text": err.Error()}}
		}
		return aws.ToString(out.SecretString), nil
	}
}
