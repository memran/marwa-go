// Package storage keeps files on the local disk or in S3 and compatible
// services. Keys look like paths: "invoices/2026/42.pdf".
package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/memran/marwa-go/apperr"
)

// ErrNotFound means that there is no such file.
var ErrNotFound = apperr.NotFound("there is no such file")

// Info describes a file.
type Info struct {
	Key         string    `json:"key"`
	Size        int64     `json:"size"`
	ContentType string    `json:"content_type"`
	ModifiedAt  time.Time `json:"modified_at"`
}

// Storage keeps files.
type Storage interface {
	// Put stores a file, replacing one with the same key. Readers see the old
	// or the new one, never a part. size is -1 if it is not known.
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	// Get opens a file, or returns ErrNotFound.
	Get(ctx context.Context, key string) (io.ReadCloser, Info, error)
	Stat(ctx context.Context, key string) (Info, error)
	// Delete removes a file. It is no error if there is none.
	Delete(ctx context.Context, key string) error
	// List returns the files whose keys start with a prefix.
	List(ctx context.Context, prefix string) ([]Info, error)
	// URL returns an address that lets anybody download the file for a while.
	URL(ctx context.Context, key string, valid time.Duration) (string, error)
	Ping(ctx context.Context) error
}

func check(key string) error {
	if !fs.ValidPath(key) || key == "." || len(key) > 900 || strings.ContainsAny(key, "\\\x00:") || strings.HasPrefix(key, tempPrefix) {
		return errors.New("storage: not a valid key")
	}
	return nil
}
