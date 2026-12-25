package storage

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLocal(t *testing.T) {
	l, err := OpenLocal(t.TempDir(), "http://x/files", []byte("key"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.root.Close()
	suite(t, l)

	link, err := l.URL(t.Context(), "a/b c.txt", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	get := func(query, key string) (*httptest.ResponseRecorder, error) {
		w := httptest.NewRecorder()
		return w, l.Serve(w, httptest.NewRequest("GET", "/?"+query, nil), key)
	}
	if w, err := get(u.RawQuery, "a/b c.txt"); err != nil || w.Body.String() != "hello" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Error(err, w)
	}
	if _, err := get(u.RawQuery, "a/other.txt"); err == nil {
		t.Error("a link works for another file")
	}
	if _, err := get(strings.Replace(u.RawQuery, "expires=", "expires=9", 1), "a/b c.txt"); err == nil {
		t.Error("a link can be prolonged")
	}
	old, _ := l.URL(t.Context(), "a/b c.txt", -time.Minute)
	u, _ = url.Parse(old)
	if _, err := get(u.RawQuery, "a/b c.txt"); err == nil {
		t.Error("an old link works")
	}
}

func suite(t *testing.T, s Storage) {
	ctx := t.Context()
	put := func(key, text string) {
		t.Helper()
		if err := s.Put(ctx, key, strings.NewReader(text), int64(len(text)), "text/plain; charset=utf-8"); err != nil {
			t.Fatal(err)
		}
	}
	put("a/b c.txt", "first")
	put("a/b c.txt", "hello")
	put("b.txt", "")
	r, info, err := s.Get(ctx, "a/b c.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "hello" || info.Size != 5 || !strings.HasPrefix(info.ContentType, "text/plain") {
		t.Error(string(b), info)
	}
	if list, err := s.List(ctx, "a/"); err != nil || len(list) != 1 || list[0].Key != "a/b c.txt" {
		t.Error(list, err)
	}
	for _, key := range []string{"../x", "/x", "a/../../x", "", ".", `a\b`, "c:x"} {
		if err := s.Put(ctx, key, strings.NewReader(""), 0, ""); err == nil {
			t.Errorf("accepted the key %q", key)
		}
	}
	for range 2 {
		if err := s.Delete(ctx, "a/b c.txt"); err != nil {
			t.Error(err)
		}
	}
	if _, _, err := s.Get(ctx, "a/b c.txt"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if _, err := s.Stat(ctx, "a/b c.txt"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	put("a/b c.txt", "hello")
	if err := s.Ping(ctx); err != nil {
		t.Error(err)
	}
}

// TestS3 talks to a small imitation of S3, or to a real service if
// TEST_S3_ENDPOINT, TEST_S3_BUCKET and the usual AWS variables are set.
func TestS3(t *testing.T) {
	o := S3Options{Endpoint: os.Getenv("TEST_S3_ENDPOINT"), Bucket: os.Getenv("TEST_S3_BUCKET"), Region: "us-east-1",
		AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"), SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY")}
	if o.Endpoint == "" {
		fake := httptest.NewServer(&fakeS3{files: map[string][]byte{}})
		defer fake.Close()
		o = S3Options{Endpoint: fake.URL, Region: "us-east-1", Bucket: "bucket", AccessKey: "a", SecretKey: "b"}
	}
	s, err := OpenS3(o)
	if err != nil {
		t.Fatal(err)
	}
	suite(t, s)
	link, err := s.URL(t.Context(), "a/b c.txt", time.Minute)
	if err != nil || !strings.Contains(link, "X-Amz-Signature=") {
		t.Fatal(link, err)
	}
	r, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if b, _ := io.ReadAll(r.Body); string(b) != "hello" {
		t.Error(string(b))
	}
}

type fakeS3 struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/bucket"), "/")
	const modified = "Mon, 02 Jan 2006 15:04:05 GMT"
	switch {
	case key == "" && r.Method == "GET":
		type content struct {
			Key, LastModified string
			Size              int
		}
		var result struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []content
		}
		for k, v := range f.files {
			if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				result.Contents = append(result.Contents, content{k, "2006-01-02T15:04:05Z", len(v)})
			}
		}
		_ = xml.NewEncoder(w).Encode(result)
	case key == "": // the bucket exists
	case r.Method == "PUT":
		b, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING") { // SIZE;signature CRLF data CRLF ...
			var data []byte
			for rest := string(b); ; {
				head, tail, _ := strings.Cut(rest, "\r\n")
				var n int
				_, _ = fmt.Sscanf(head, "%x", &n)
				if n == 0 {
					break
				}
				data, rest = append(data, tail[:n]...), tail[n+2:]
			}
			b = data
		}
		f.files[key] = b
		w.Header().Set("ETag", `"x"`)
	case r.Method == "DELETE":
		delete(f.files, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		b, ok := f.files[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			if r.Method == "GET" {
				_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
			}
			return
		}
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("Last-Modified", modified)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		if r.Method == "GET" {
			_, _ = w.Write(b)
		}
	}
}
