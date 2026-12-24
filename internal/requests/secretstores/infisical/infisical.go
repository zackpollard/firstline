// Package infisical reads the secrets in one folder of an Infisical project.
package infisical

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

var (
	errLogin   = errors.New("it refused the login. Check the client ID and the client secret, and that they're from the Infisical at this address. The American and the European cloud have separate accounts")
	errLocked  = errors.New("it has locked this login for a few minutes, after too many wrong ones. Correct the client secret, wait, and try again")
	errUsedUp  = errors.New("the client secret has expired or was used too often. Create another one in Infisical")
	errFrom    = errors.New("it doesn't take this login from Firstline's IP address. Check the trusted IPs of the machine identity")
	errPath    = errors.New("it's Infisical, but not at that path. Use the address without anything after the name and the port. A proxy that serves it below a path has to remove the path")
	errOld     = errors.New("it's a version of Infisical that Firstline can't read secrets from. Update whichever of the two is old")
	errProject = errors.New("it has no project with that ID. Copy the ID from the project's settings, because the name doesn't work")
	errFolder  = errors.New("the project has no such folder in that environment. Check both. An environment goes by its slug, such as prod")
	errKey     = errors.New("there's no such key in the folder")
	errMayNot  = errors.New("the machine identity may not read there. Add it to the project, with a role that can list and read its secrets")
	errRefused = errors.New("it refused to show the folder or the key. Check the project, the environment and what the login may read")
)

// refusal is what an answer means. The versions of Infisical word some of them differently. What
// was asked for turns up in a few, so the beginnings of those come first.
func refusal(status int, said string) error {
	for _, m := range []struct {
		begins string
		err    error
	}{
		{"Route ", errPath},
		{"Secret with name ", errKey},
		{"Folder with path ", errFolder},
		{"Project with ID ", errProject},
		{"No identity with ", errLogin},
	} {
		if strings.HasPrefix(said, m.begins) {
			return m.err
		}
	}
	switch {
	case strings.Contains(said, "current IP address"):
		return errFrom
	case strings.Contains(said, "temporarily locked"):
		return errLocked
	case strings.Contains(said, "Access denied due to"):
		return errUsedUp
	case status == http.StatusUnauthorized:
		return errLogin
	case status == http.StatusForbidden:
		return errMayNot
	}
	return errRefused
}

// versions are the ways to read secrets, newest first. The second is for servers before 0.150,
// from October 2025. Infisical's own Compose file named an image from before that until 2026.
var versions = []struct{ path, project, imports string }{
	{"/api/v4/secrets", "projectId", "includeImports"},
	{"/api/v3/secrets/raw", "workspaceId", "include_imports"},
}

type folder struct {
	client  integration.HTTP
	cfg     map[string]string
	token   string
	version int // of versions, the one that the server knows
}

func (f *folder) send(ctx context.Context, method, path string, body []byte, out any) error {
	// The CLI and Infisical's documentation have the address with /api.
	req, err := http.NewRequestWithContext(ctx, method, secretstores.Root(f.cfg["address"], "/api")+path, bytes.NewReader(body))
	if err != nil {
		return secretstores.ErrOther
	}
	req.Header.Set("Content-Type", "application/json")
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}
	return secretstores.Ask(f.client, req, out, func(status int, answer []byte) error {
		var said struct{ Message any }
		if json.Unmarshal(answer, &said) != nil || said.Message == nil {
			return secretstores.ErrOther
		}
		text, _ := said.Message.(string) // a few have a list there
		return refusal(status, text)
	})
}

// Check signs in, unless that's done already.
func (f *folder) Check(ctx context.Context) error {
	if f.token != "" {
		return nil
	}
	login, _ := json.Marshal(map[string]string{"clientId": f.cfg["clientId"], "clientSecret": f.cfg["clientSecret"]}) // strings always encode
	var auth struct{ AccessToken string }
	err := f.send(ctx, http.MethodPost, "/api/v1/auth/universal-auth/login", login, &auth)
	if errors.Is(err, errMayNot) || errors.Is(err, errRefused) {
		return errLogin
	}
	if err != nil {
		return err
	}
	if auth.AccessToken == "" {
		return secretstores.ErrOther
	}
	f.token = auth.AccessToken
	return nil
}

func (f *folder) read(ctx context.Context, path string, more url.Values, out any) error {
	if err := f.Check(ctx); err != nil {
		return err
	}
	for ; f.version < len(versions); f.version++ {
		v := versions[f.version]
		q := url.Values{
			v.project: {f.cfg["projectId"]}, "environment": {f.cfg["environment"]}, "secretPath": {"/" + strings.TrimLeft(f.cfg["folder"], "/")},
			"expandSecretReferences": {"false"}, v.imports: {"false"},
		}
		maps.Copy(q, more)
		if err := f.send(ctx, http.MethodGet, v.path+path+"?"+q.Encode(), nil, out); !errors.Is(err, errPath) {
			return err
		}
	}
	return errOld
}

func (f *folder) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	var res struct{ Secrets []struct{ SecretKey string } }
	if err := f.read(ctx, "", url.Values{"viewSecretValue": {"false"}}, &res); err != nil {
		return nil, err
	}
	if res.Secrets == nil { // an empty folder has an empty list
		return nil, secretstores.ErrOther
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
			Kind: "infisical", Name: "Infisical", Description: "One folder of a project, in Infisical Cloud or on your own server.", Docs: "docs/responder.md#secrets-in-infisical",
			Fields: []integration.Field{
				{Name: "address", Label: "Address", Help: "https://app.infisical.com for the American cloud, https://eu.infisical.com for the European one, or your own server's, such as https://infisical.example.com or http://192.0.2.10:8080.", Type: "url", Default: "https://app.infisical.com", Pattern: `^[^?#]*$`},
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
						{Say: "In Infisical, make a project for Firstline and put only the keys it needs there."},
						{Say: "Under **Access Control → Machine Identities** in the organization, create an identity for Firstline. Add it to the project with the role **Viewer**, which can read everything in that project. Give it no other project."},
						{Say: "Under **Universal Auth** of the identity, create a client secret."},
						{Say: "Enter the address, the project's ID, the environment, the folder and both parts of the login here."},
					},
					Test: integration.Step{Say: "Save it and press **Test login**. That lists the names of the keys in the folder. What else the identity can read, only Infisical shows."},
					Notes: []integration.Step{
						{Say: "If your plan has custom roles, the keys can stay in a folder of a project you have already. Give the identity a role that can list and read secrets in that environment and folder only."},
					},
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
