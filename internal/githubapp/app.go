// Package githubapp exchanges GitHub App credentials for short-lived access.
package githubapp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

var client = outbound.Client(outbound.Options{NoRedirects: true})

func Server(raw string) (string, error) {
	if raw == "" {
		return "https://github.com", nil
	}
	u, err := url.Parse(strings.TrimSuffix(raw, "/"))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("give the HTTPS address of the GitHub server")
	}
	if u.Port() == "443" {
		u.Host = u.Hostname()
	}
	return "https://" + strings.ToLower(u.Host), nil
}

func Matches(server, address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := u.Host
	if u.Scheme == "ssh" || u.Port() == "443" {
		host = u.Hostname()
	}
	return strings.EqualFold(server, "https://"+host)
}

func key(raw string) (*rsa.PrivateKey, error) {
	b, _ := pem.Decode([]byte(raw))
	if b != nil {
		if k, e := x509.ParsePKCS1PrivateKey(b.Bytes); e == nil {
			return k, nil
		}
		if k, e := x509.ParsePKCS8PrivateKey(b.Bytes); e == nil {
			if r, ok := k.(*rsa.PrivateKey); ok {
				return r, nil
			}
		}
	}
	return nil, errors.New("check the GitHub App RSA private key")
}

func Seal(box *secretbox.Box, raw string) (string, error) {
	if _, err := key(raw); err != nil {
		return "", err
	}
	return box.Seal("github-app", raw), nil
}

func jwt(a store.GitHubApp, box *secretbox.Box, now time.Time) (string, error) {
	raw, err := box.Open("github-app", a.KeyEnc)
	if err != nil {
		return "", errors.New("could not open the GitHub App key")
	}
	k, err := key(raw)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString
	claims := fmt.Sprintf(`{"iat":%d,"exp":%d,"iss":%d}`, now.Unix()-60, now.Unix()+540, a.ID)
	data := enc([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc([]byte(claims))
	sum := sha256.Sum256([]byte(data))
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("could not sign the GitHub request")
	}
	return data + "." + enc(sig), nil
}

// Refused is an answer that stays the same until somebody changes the app or its access on GitHub.
type Refused string

func (r Refused) Error() string { return string(r) }

// Limited is a rate limit, with when it ends.
type Limited struct{ Until time.Time }

func (Limited) Error() string { return "GitHub rate limit reached. Try again later" }

const (
	errMissing = Refused("check Repository access in the GitHub App installation settings. The installation does not cover this repository")
	// ErrNotInstalled also stands for an installation that was removed.
	ErrNotInstalled = Refused("GitHub could not confirm this installation belongs to the app")
)

// Status is 429 for every rate limit, and otherwise the one GitHub sent. It also returns when to ask again,
// if that's known.
func Status(res *http.Response, data []byte, now time.Time) (status int, retry time.Time) {
	status = res.StatusCode
	after, used := res.Header.Get("Retry-After"), res.Header.Get("X-RateLimit-Remaining") == "0"
	if status == http.StatusForbidden && (after != "" || used || bytes.Contains(data, []byte("rate limit"))) {
		status = http.StatusTooManyRequests
	}
	if n, err := strconv.ParseUint(after, 10, 32); err == nil {
		retry = now.Add(time.Duration(n) * time.Second)
	} else if at, err := http.ParseTime(after); err == nil {
		retry = at
	} else if status == http.StatusTooManyRequests {
		retry = now.Add(time.Minute) // what GitHub asks for when it doesn't say
		if n, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && used {
			retry = time.Unix(n, 0)
		}
	}
	return status, retry
}

// Denied reports whether GitHub no longer takes a token for what it was asked.
func Denied(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound
}

func request(ctx context.Context, server, path, bearer string, body, out any) error {
	root := server + "/api/v3"
	if server == "https://github.com" {
		root = "https://api.github.com"
	}
	method := "GET"
	var buf bytes.Buffer
	if body != nil {
		method = "POST"
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, root+path, &buf)
	if err != nil {
		return errors.New("invalid GitHub address")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return errors.New("could not reach GitHub")
	}
	defer res.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	switch status, retry := Status(res, data, time.Now()); {
	case status == 429:
		return Limited{retry}
	case status == 401:
		return Refused("GitHub rejected the app. Check its ID and private key")
	case status == 403:
		return Refused("GitHub refused the app. Check whether its installation is suspended")
	case status == 404:
		return errMissing
	case status < 200 || status >= 300:
		return fmt.Errorf("GitHub returned HTTP %d", status)
	}
	if readErr != nil || json.Unmarshal(data, out) != nil {
		return errors.New("could not read GitHub's response")
	}
	return nil
}

type account struct{ Login, Type string }

var segment = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func Convert(ctx context.Context, box *secretbox.Box, server, code string) (store.GitHubApp, error) {
	var a store.GitHubApp
	if !segment.MatchString(code) {
		return a, errors.New("invalid GitHub code")
	}
	var result struct {
		ID              int64
		Name, Slug, PEM string
		Owner           account
	}
	err := request(ctx, server, "/app-manifests/"+code+"/conversions", "", struct{}{}, &result)
	if errors.Is(err, errMissing) {
		return a, errors.New("the GitHub code expired or was already used. Connect again")
	}
	if err != nil {
		return a, err
	}
	if result.ID <= 0 || !segment.MatchString(result.Slug) || !segment.MatchString(result.Owner.Login) {
		return a, errors.New("invalid GitHub App details")
	}
	sealed, err := Seal(box, result.PEM)
	if err != nil {
		return a, err
	}
	return store.GitHubApp{ID: result.ID, Server: server, Name: result.Name, Slug: result.Slug, Owner: result.Owner.Login, Organisation: result.Owner.Type == "Organization", KeyEnc: sealed}, nil
}

type Installation struct {
	ID          int64             `json:"id"`
	AppID       int64             `json:"app_id"`
	Account     account           `json:"account"`
	Permissions map[string]string `json:"permissions"`
	Selection   string            `json:"repository_selection"`
}

// Install asks GitHub about an installation of this app, or about its only one when n is 0.
func Install(ctx context.Context, box *secretbox.Box, a store.GitHubApp, n int64) (Installation, error) {
	var i Installation
	j, err := jwt(a, box, time.Now())
	if err != nil {
		return i, err
	}
	if n == 0 {
		var installs []Installation
		err := request(ctx, a.Server, "/app/installations?per_page=2", j, nil, &installs)
		if errors.Is(err, errMissing) || err == nil && len(installs) == 0 {
			return i, ErrNotInstalled
		}
		if err != nil {
			return i, err
		}
		if len(installs) > 1 {
			return i, errors.New("this app has multiple installations. Set githubApp.installation in the config file to check one")
		}
		n = installs[0].ID
	}
	err = request(ctx, a.Server, fmt.Sprintf("/app/installations/%d", n), j, nil, &i)
	if errors.Is(err, errMissing) || err == nil && (n <= 0 || i.ID != n || i.AppID != a.ID || !segment.MatchString(i.Account.Login)) {
		return i, ErrNotInstalled
	}
	return i, err
}

type token struct {
	Token   string
	Expires time.Time `json:"expires_at"`
}

type scope struct{ revision, path, permission string }

type Cache struct {
	mu     sync.Mutex
	tokens map[scope]token
}

// Token returns one that works for a single repository and permission. GitHub ends a token early when the app
// loses access. Pass the one it no longer takes, to get another or hear what's missing.
func (c *Cache) Token(ctx context.Context, db *store.Store, box *secretbox.Box, address, permission, denied string) (string, error) {
	a, err := db.GitHubApp(ctx)
	if err != nil {
		return "", err
	}
	if a.ID == 0 {
		return "", errors.New("connect GitHub under Connected tools")
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || !Matches(a.Server, address) {
		return "", errors.New("use a repository on the connected GitHub server")
	}
	path := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	_, repo, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !ok || repo == "" || strings.Contains(repo, "/") {
		return "", errMissing
	}
	k := scope{a.Revision, path, permission}
	now := time.Now()
	c.mu.Lock()
	if c.tokens == nil {
		c.tokens = make(map[scope]token)
	}
	for key, t := range c.tokens {
		if key.revision != a.Revision || t.Token == denied || !t.Expires.After(now.Add(5*time.Minute)) {
			delete(c.tokens, key)
		}
	}
	cached := c.tokens[k]
	c.mu.Unlock()
	if cached.Token != "" {
		return cached.Token, nil
	}
	j, err := jwt(a, box, now)
	if err != nil {
		return "", err
	}
	var i Installation
	if err = request(ctx, a.Server, "/repos"+path+"/installation", j, nil, &i); err != nil {
		return "", err
	}
	if i.ID <= 0 || i.AppID != a.ID || a.Installation != 0 && i.ID != a.Installation {
		return "", errMissing
	}
	level := "read"
	if permission == "actions" {
		level = "write"
	}
	if got := i.Permissions[permission]; got != "write" && got != level {
		return "", Refused(fmt.Sprintf("the installation lacks %s: %s. Change Repository permissions in the GitHub App settings and approve the update", permission, level))
	}
	var t token
	err = request(ctx, a.Server, fmt.Sprintf("/app/installations/%d/access_tokens", i.ID), j, map[string]any{"repositories": []string{repo}, "permissions": map[string]string{permission: level}}, &t)
	if err != nil {
		return "", err
	}
	if t.Token == "" || !t.Expires.After(now.Add(5*time.Minute)) {
		return "", errors.New("GitHub did not issue a usable installation token")
	}
	c.mu.Lock()
	c.tokens[k] = t
	c.mu.Unlock()
	return t.Token, nil
}

func Repositories(ctx context.Context, box *secretbox.Box, a store.GitHubApp) ([]string, error) {
	j, err := jwt(a, box, time.Now())
	if err != nil {
		return nil, err
	}
	var t token
	if err = request(ctx, a.Server, fmt.Sprintf("/app/installations/%d/access_tokens", a.Installation), j, map[string]any{"permissions": map[string]string{"metadata": "read"}}, &t); err != nil {
		return nil, err
	}
	if t.Token == "" {
		return nil, errors.New("GitHub did not issue a metadata token")
	}
	var names []string
	for page := 1; page <= 1000; page++ {
		var list struct {
			Repositories []struct {
				Name string `json:"full_name"`
			}
		}
		if err = request(ctx, a.Server, fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), t.Token, nil, &list); err != nil {
			return nil, err
		}
		for _, r := range list.Repositories {
			names = append(names, r.Name)
		}
		if len(list.Repositories) < 100 {
			return names, nil
		}
	}
	return nil, errors.New("too many repositories to list")
}
