package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/url"
	"path"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/zackpollard/firstline/internal/domain"
)

func prefix(raw string) (string, error) {
	p := strings.Trim(raw, "/")
	if p == "" {
		return "", nil
	}
	if !fs.ValidPath(p) || p == "." || strings.Contains(p, "\\") {
		return "", errors.New("invalid publish prefix")
	}
	return p + "/", nil
}

func (s *Service) s3(ctx context.Context, t domain.PublishTarget, files snapshot, secret string) error {
	var keys struct{ AccessKey, SecretKey, SessionToken string }
	if json.Unmarshal([]byte(secret), &keys) != nil || keys.AccessKey == "" || keys.SecretKey == "" {
		return errors.New("the S3 credential needs accessKey and secretKey")
	}
	base, err := prefix(t.Prefix)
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
		Transport:  s.client.Transport,
		MaxRetries: 1,
	})
	if err != nil {
		return errors.New("invalid S3 client settings")
	}
	old, err := s3Manifest(ctx, client, t.Bucket, base+manifestName)
	if err != nil {
		return err
	}
	d := files.diff(old)
	if len(d.put)+len(d.remove) == 0 {
		return nil
	}
	put := func(name string, data []byte) error {
		content := mime.TypeByExtension(path.Ext(name))
		if content == "" {
			content = "application/octet-stream"
		}
		_, err := client.PutObject(ctx, t.Bucket, base+name, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{
			ContentType:      content,
			CacheControl:     "public, max-age=30, must-revalidate",
			DisableMultipart: true,
		})
		if err != nil {
			return s3Error("upload a file", err)
		}
		return nil
	}
	if err := put(manifestName, d.pending.bytes()); err != nil {
		return err
	}
	for _, name := range d.put {
		if err := put(name, files[name]); err != nil {
			return err
		}
	}
	for _, name := range d.remove {
		if err := client.RemoveObject(ctx, t.Bucket, base+name, minio.RemoveObjectOptions{}); err != nil {
			return s3Error("remove a stale file", err)
		}
	}
	return put(manifestName, d.hashes.bytes())
}

func s3Manifest(ctx context.Context, c *minio.Client, bucket, key string) (manifest, error) {
	obj, err := c.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, s3Error("open the manifest", err)
	}
	defer func() { _ = obj.Close() }()
	data, err := io.ReadAll(io.LimitReader(obj, 16<<20))
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return manifest{}, nil
		}
		return nil, s3Error("read the manifest", err)
	}
	return parseManifest(data)
}

func s3Error(action string, err error) error {
	if status := minio.ToErrorResponse(err).StatusCode; status > 0 {
		return fmt.Errorf("S3 returned HTTP %d trying to %s", status, action)
	}
	return fmt.Errorf("could not %s on S3", action)
}
