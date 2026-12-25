package storage

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/memran/marwa-go/apperr"
)

const tempPrefix = ".uploading-"

// Local keeps files in a directory, which it cannot leave. It is for a single
// instance.
type Local struct {
	root *os.Root
	base string
	key  []byte
}

// OpenLocal creates the directory if necessary. base is the address under
// which Handler answers, and key signs the addresses that URL returns.
func OpenLocal(dir, base string, key []byte) (*Local, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	return &Local{root, strings.TrimSuffix(base, "/"), key}, err
}

func (l *Local) Put(ctx context.Context, key string, r io.Reader, size int64, _ string) (err error) {
	if err := check(key); err != nil {
		return err
	}
	if err := l.root.MkdirAll(filepath.FromSlash(path.Dir(key)), 0o750); err != nil {
		return err
	}
	temp := tempPrefix + rand.Text()
	f, err := l.root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = l.root.Remove(temp)
		}
	}()
	n, err := io.Copy(f, r)
	if err == nil && size >= 0 && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err = errors.Join(err, f.Sync(), f.Close(), ctx.Err()); err != nil {
		return err
	}
	return l.root.Rename(temp, filepath.FromSlash(key))
}

func (l *Local) info(key string, s fs.FileInfo) Info {
	t := mime.TypeByExtension(path.Ext(key))
	if t == "" {
		t = "application/octet-stream"
	}
	return Info{key, s.Size(), t, s.ModTime().UTC()}
}

func (l *Local) open(key string) (*os.File, Info, error) {
	if check(key) != nil {
		return nil, Info{}, ErrNotFound
	}
	f, err := l.root.Open(filepath.FromSlash(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Info{}, ErrNotFound
	}
	if err != nil {
		return nil, Info{}, err
	}
	s, err := f.Stat()
	if err == nil && s.IsDir() {
		err = ErrNotFound
	}
	if err != nil {
		f.Close()
		return nil, Info{}, err
	}
	return f, l.info(key, s), nil
}

func (l *Local) Get(_ context.Context, key string) (io.ReadCloser, Info, error) {
	f, info, err := l.open(key)
	if err != nil {
		return nil, info, err // not a nil *os.File in an interface
	}
	return f, info, nil
}

func (l *Local) Stat(_ context.Context, key string) (Info, error) {
	f, info, err := l.open(key)
	if err == nil {
		f.Close()
	}
	return info, err
}

func (l *Local) Delete(_ context.Context, key string) error {
	if err := check(key); err != nil {
		return err
	}
	if err := l.root.Remove(filepath.FromSlash(key)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (l *Local) List(ctx context.Context, prefix string) ([]Info, error) {
	list := []Info{}
	err := fs.WalkDir(l.root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, tempPrefix) || !strings.HasPrefix(p, prefix) {
			return errors.Join(err, ctx.Err())
		}
		s, err := d.Info()
		if err == nil {
			list = append(list, l.info(p, s))
		}
		return err
	})
	return list, err
}

func (l *Local) sign(key, expires string) string {
	h := hmac.New(sha256.New, l.key)
	h.Write([]byte(expires + "\n" + key))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (l *Local) URL(_ context.Context, key string, valid time.Duration) (string, error) {
	if err := check(key); err != nil {
		return "", err
	}
	expires := strconv.FormatInt(time.Now().Add(valid).Unix(), 10)
	return l.base + "/" + (&url.URL{Path: key}).EscapedPath() + "?expires=" + expires + "&signature=" + l.sign(key, expires), nil
}

// Serve answers a request for an address made by URL.
func (l *Local) Serve(w http.ResponseWriter, r *http.Request, key string) error {
	expires := r.URL.Query().Get("expires")
	until, _ := strconv.ParseInt(expires, 10, 64)
	if !hmac.Equal([]byte(l.sign(key, expires)), []byte(r.URL.Query().Get("signature"))) || time.Now().Unix() > until {
		return apperr.Forbidden("this link is not valid or has expired")
	}
	f, info, err := l.open(key)
	if err != nil {
		return err
	}
	defer f.Close()
	// Files of users must not run as pages of the application.
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(key)}))
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Content-Type", info.ContentType)
	http.ServeContent(w, r, "", info.ModifiedAt, f)
	return nil
}

// Close releases the directory.
func (l *Local) Close() { _ = l.root.Close() }

func (l *Local) Ping(context.Context) error {
	_, err := l.root.Stat(".")
	return err
}
