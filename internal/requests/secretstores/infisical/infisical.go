// Package infisical reads the secrets in one folder of an Infisical project.
package infisical

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

var (
	errNoAnswer = errors.New("it didn't answer. Check its address")
	errLogin    = errors.New("it refused the login. Check the client ID, the client secret and the address")
	errFolder   = errors.New("it refused to show the folder or the key. Check that they exist and what the login may read")
)

type folder struct {
	client integration.HTTP
	cfg    map[string]string
	token  string
}

// send decodes an answer into out, or returns refused when there's no usable one.
func (f *folder) send(ctx context.Context, method, path string, body []byte, refused error, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(f.cfg["address"], "/")+path, bytes.NewReader(body))
	if err != nil {
		return errNoAnswer
	}
	req.Header.Set("Content-Type", "application/json")
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}
	res, err := f.client.Do(req)
	if err != nil {
		return errNoAnswer
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return refused
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errNoAnswer
	}
	return nil
}

// Check signs in, unless that's done already.
func (f *folder) Check(ctx context.Context) error {
	if f.token != "" {
		return nil
	}
	login, _ := json.Marshal(map[string]string{"clientId": f.cfg["clientId"], "clientSecret": f.cfg["clientSecret"]}) // strings always encode
	var auth struct{ AccessToken string }
	if err := f.send(ctx, http.MethodPost, "/api/v1/auth/universal-auth/login", login, errLogin, &auth); err != nil {
		return err
	}
	if auth.AccessToken == "" {
		return errLogin
	}
	f.token = auth.AccessToken
	return nil
}

func (f *folder) read(ctx context.Context, path string, more url.Values, out any) error {
	if err := f.Check(ctx); err != nil {
		return err
	}
	q := url.Values{
		"projectId": {f.cfg["projectId"]}, "environment": {f.cfg["environment"]}, "secretPath": {"/" + strings.TrimLeft(f.cfg["folder"], "/")},
		"expandSecretReferences": {"false"}, "includeImports": {"false"},
	}
	maps.Copy(q, more)
	return f.send(ctx, http.MethodGet, "/api/v4/secrets"+path+"?"+q.Encode(), nil, errFolder, out)
}

func (f *folder) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	var res struct{ Secrets []struct{ SecretKey string } }
	if err := f.read(ctx, "", url.Values{"viewSecretValue": {"false"}}, &res); err != nil {
		return nil, err
	}
	if res.Secrets == nil { // an empty folder has an empty list
		return nil, errNoAnswer
	}
	var found []secretstores.StoreKey
	for _, sec := range res.Secrets {
		found = append(found, secretstores.StoreKey{Key: sec.SecretKey})
	}
	return found, nil
}

func (f *folder) Fetch(ctx context.Context, key string) (string, error) {
	var res struct {
		Secret struct {
			SecretValue       string
			SecretValueHidden bool
		}
	}
	err := f.read(ctx, "/"+url.PathEscape(key), nil, &res)
	if err != nil || res.Secret.SecretValueHidden { // a login that may only list keys gets a placeholder that looks like a value
		return "", err
	}
	return res.Secret.SecretValue, nil
}

func Definition() secretstores.Definition {
	return secretstores.Definition{
		Info: integration.Info{
			Kind: "infisical", Name: "Infisical", Description: "One folder of a project, in Infisical Cloud or on your own server.", Docs: "docs/responder.md#ask-an-app-a-question",
			Fields: []integration.Field{
				{Name: "address", Label: "Address", Help: "Accounts on the European site use https://eu.infisical.com.", Type: "url", Default: "https://app.infisical.com", Pattern: `^[^?#]*$`},
				integration.Required("projectId", "Project ID", "text"),
				{Name: "environment", Label: "Environment", Help: "Its slug, such as prod.", Type: "text", Required: true},
				{Name: "folder", Label: "Folder", Type: "text", Default: "/"},
				integration.Required("clientId", "Client ID", "secret"),
				integration.Required("clientSecret", "Client secret", "secret"),
			},
			Display: integration.Display{
				Key: &integration.Field{Name: "key", Label: "Key", Help: "Its name in the folder, such as QUEUE_READ.", Type: "text", Required: true, Pattern: `^[^/\\]*[^/\\.][^/\\]*$`},
				Guide: &integration.Guide{
					Steps: []integration.Step{
						{Say: "In Infisical, make a folder that holds only the keys Firstline needs."},
						{Say: "Create a machine identity for Firstline. Give it a project role that can list and read secrets in this environment and folder only, and remove broader roles."},
						{Say: "Turn on **Universal Auth** for it and create a client secret."},
						{Say: "Enter the project's ID, the environment, the folder and both parts of the login here."},
					},
					Test: integration.Step{Say: "Save it and press **Test login**. That lists the names of the keys in the folder. What else the identity can read, only Infisical shows."},
				},
			},
		},
		Build: func(rt integration.Runtime, cfg map[string]string) (secretstores.Store, error) {
			return &folder{client: rt.HTTP(), cfg: cfg}, nil
		},
		Example: map[string]string{
			"address": "https://example.invalid", "projectId": "jobs", "environment": "prod",
			"clientId": "private-value", "clientSecret": "private-value",
		},
		ExampleKey: "QUEUE_READ",
		NotKeys:    []string{"..", "folder/QUEUE_READ"},
	}
}
