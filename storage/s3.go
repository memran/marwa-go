package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3 keeps files in a bucket.
type S3 struct {
	client *minio.Client
	bucket string
}

// S3Options locate a bucket.
type S3Options struct {
	Endpoint  string // such as https://s3.eu-central-1.amazonaws.com
	Region    string
	Bucket    string
	AccessKey string // empty: from the environment or the role of the machine
	SecretKey string
}

// OpenS3 creates a client. It does not connect yet.
func OpenS3(o S3Options) (*S3, error) {
	u, err := url.Parse(o.Endpoint)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("s3: the endpoint must look like https://host")
	}
	auth := credentials.NewStaticV4(o.AccessKey, o.SecretKey, "")
	if o.AccessKey == "" {
		auth = credentials.NewChainCredentials([]credentials.Provider{&credentials.EnvAWS{}, &credentials.IAM{}})
	}
	c, err := minio.New(u.Host, &minio.Options{Creds: auth, Secure: u.Scheme == "https", Region: o.Region})
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	return &S3{c, o.Bucket}, nil
}

func s3Error(err error) error {
	if err != nil && minio.ToErrorResponse(err).StatusCode == http.StatusNotFound && minio.ToErrorResponse(err).Code != "NoSuchBucket" {
		return ErrNotFound
	}
	return err
}

func s3Info(o minio.ObjectInfo) Info {
	return Info{o.Key, o.Size, o.ContentType, o.LastModified.UTC()}
}

func (s *S3) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if err := check(key); err != nil {
		return err
	}
	_, err := s.client.PutObject(ctx, s.bucket, key, r, size, minio.PutObjectOptions{ContentType: contentType})
	return err
}

func (s *S3) Get(ctx context.Context, key string) (io.ReadCloser, Info, error) {
	if check(key) != nil {
		return nil, Info{}, ErrNotFound
	}
	o, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, Info{}, s3Error(err)
	}
	info, err := o.Stat() // sends the request
	if err != nil {
		o.Close()
		return nil, Info{}, s3Error(err)
	}
	return o, s3Info(info), nil
}

func (s *S3) Stat(ctx context.Context, key string) (Info, error) {
	if check(key) != nil {
		return Info{}, ErrNotFound
	}
	o, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	return s3Info(o), s3Error(err)
}

func (s *S3) Delete(ctx context.Context, key string) error {
	if err := check(key); err != nil {
		return err
	}
	return s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}

func (s *S3) List(ctx context.Context, prefix string) ([]Info, error) {
	list := []Info{}
	for o := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if o.Err != nil {
			return nil, o.Err
		}
		list = append(list, s3Info(o))
	}
	return list, nil
}

func (s *S3) URL(ctx context.Context, key string, valid time.Duration) (string, error) {
	if err := check(key); err != nil {
		return "", err
	}
	u, err := s.client.PresignedGetObject(ctx, s.bucket, key, valid, url.Values{"response-content-disposition": {"attachment"}})
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (s *S3) Ping(ctx context.Context) error {
	ok, err := s.client.BucketExists(ctx, s.bucket)
	if err == nil && !ok {
		err = fmt.Errorf("s3: there is no bucket %q", s.bucket)
	}
	return err
}
