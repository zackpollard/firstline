// Package s3 publishes the status page to a bucket.
package s3

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

func upload(ctx context.Context, rt integration.Runtime, t targets.Target, files targets.Files, secret string) error {
	var keys struct{ AccessKey, SecretKey, SessionToken string }
	if json.Unmarshal([]byte(secret), &keys) != nil || keys.AccessKey == "" || keys.SecretKey == "" {
		return errors.New("the S3 credential needs accessKey and secretKey")
	}
	base, err := targets.Prefix(t.Prefix)
	if err != nil {
		return err
	}
	endpoint := t.Endpoint
	if endpoint == "" {
		endpoint = "s3.amazonaws.com"
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("invalid S3 endpoint")
	}
	client, err := minio.New(u.Host, &minio.Options{
		Creds:      credentials.NewStaticV4(keys.AccessKey, keys.SecretKey, keys.SessionToken),
		Secure:     u.Scheme == "https",
		Region:     t.Region,
		Transport:  rt.Transport(),
		MaxRetries: 1,
	})
	if err != nil {
		return errors.New("invalid S3 client settings")
	}
	old, err := published(ctx, client, t.Bucket, base+targets.ManifestName)
	if err != nil {
		return err
	}
	d := files.Diff(old)
	if len(d.Put)+len(d.Remove) == 0 {
		return nil
	}
	put := func(ctx context.Context, name string, data []byte) error {
		_, err := client.PutObject(ctx, t.Bucket, base+name, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{
			ContentType:      contentType(name),
			CacheControl:     "public, max-age=30, must-revalidate",
			DisableMultipart: true,
		})
		if err != nil {
			return failure("upload a file", err)
		}
		return nil
	}
	if err := put(ctx, targets.ManifestName, d.Pending.Bytes()); err != nil {
		return err
	}
	add := func(ctx context.Context, name string) error { return put(ctx, name, files[name]) }
	remove := func(ctx context.Context, name string) error {
		if err := client.RemoveObject(ctx, t.Bucket, base+name, minio.RemoveObjectOptions{}); err != nil {
			return failure("remove a stale file", err)
		}
		return nil
	}
	pages := slices.IndexFunc(d.Put, targets.IsPage)
	if pages < 0 {
		pages = len(d.Put)
	}
	if err := parallel(ctx, d.Put[:pages], add); err != nil {
		return err
	}
	if err := parallel(ctx, d.Put[pages:], add); err != nil {
		return err
	}
	if err := parallel(ctx, d.Remove, remove); err != nil {
		return err
	}
	return put(ctx, targets.ManifestName, d.Hashes.Bytes())
}

// parallel runs do for every name, a few at a time, and stops at the first error.
func parallel(ctx context.Context, names []string, do func(context.Context, string) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	queue := make(chan string, len(names))
	for _, name := range names {
		queue <- name
	}
	close(queue)
	var wg sync.WaitGroup
	for range min(16, len(names)) {
		wg.Go(func() {
			for name := range queue {
				if ctx.Err() != nil {
					return
				}
				if err := do(ctx, name); err != nil {
					stop(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

// Go's own table lacks these, and not every system has /etc/mime.types to add them.
var contentTypes = map[string]string{".rss": "application/rss+xml", ".atom": "application/atom+xml", ".woff2": "font/woff2"}

func contentType(name string) string {
	ext := path.Ext(name)
	if t := contentTypes[ext]; t != "" {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

func published(ctx context.Context, c *minio.Client, bucket, key string) (targets.Manifest, error) {
	obj, err := c.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, failure("open the manifest", err)
	}
	defer func() { _ = obj.Close() }()
	data, err := io.ReadAll(io.LimitReader(obj, 16<<20))
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return targets.Manifest{}, nil
		}
		return nil, failure("read the manifest", err)
	}
	return targets.ParseManifest(data)
}

func failure(action string, err error) error {
	if status := minio.ToErrorResponse(err).StatusCode; status > 0 {
		return fmt.Errorf("S3 returned HTTP %d trying to %s", status, action)
	}
	return fmt.Errorf("could not %s on S3", action)
}

func Definition() targets.Definition {
	return targets.Definition{
		Info: integration.Info{
			Kind: "s3", Name: "S3 storage", Description: "A bucket at Amazon, Cloudflare R2, Backblaze, MinIO or anything else that speaks S3.", Docs: "docs/config-files.md",
			Fields: []integration.Field{
				{Name: "bucket", Label: "Bucket", Type: "text", Required: true},
				{Name: "endpoint", Label: "Endpoint", Help: "The provider's S3 address, starting with https://. Leave it empty for Amazon.", Type: "url"},
				{Name: "region", Label: "Region", Type: "text", Width: "short"},
				{Name: "prefix", Label: "Subfolder", Help: "Only if the page isn't at the top.", Type: "text", Width: "medium"},
				{Name: "secretName", Label: "Stored secret", Type: "text"},
			},
			Capabilities: []integration.Capability{{Name: "credential"}},
			Display: integration.Display{
				Place: []integration.Part{{Field: "bucket", Empty: "No bucket set"}, {Field: "prefix", Before: "/"}, {Field: "endpoint", Before: " at "}},
				Credential: &integration.Credential{Label: "Keys", Fields: []integration.Field{
					{Name: "accessKey", Label: "Access key", Type: "text", Required: true},
					{Name: "secretKey", Label: "Secret key", Type: "secret", Required: true, Secret: true},
				}},
			},
		},
		Upload: upload,
		Example: func(string) targets.Target {
			return targets.Target{Endpoint: "https://example.invalid", Bucket: "status", Region: "auto"}
		},
		ExampleSecret: `{"accessKey":"example","secretKey":"private-value"}`,
	}
}
