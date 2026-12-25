package webui_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/memran/marwa-go/testkit"
	"github.com/memran/marwa-go/webui"
)

func TestServe(t *testing.T) {
	t.Parallel()
	script := strings.Repeat("let a = 1;", 100)
	a := testkit.New(t, nil, webui.New(fstest.MapFS{
		"index.html":                {Data: []byte("<!doctype html>the page")},
		"_app/immutable/start.x.js": {Data: []byte(script)},
	}))
	ask := func(method, path, tag string) (*http.Response, string) {
		req, _ := http.NewRequest(method, a.Server.URL+path, nil)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
			req.Header.Set("Accept-Encoding", "gzip")
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r, string(b)
	}
	for _, p := range []string{"/", "/members", "/verify?token=x", "/a/b"} {
		if r, body := ask("GET", p, ""); r.StatusCode != 200 || !strings.Contains(body, "the page") || r.Header.Get("Cache-Control") != "no-cache" || r.Header.Get("Content-Security-Policy") == "" {
			t.Errorf("%s: %d %s %v", p, r.StatusCode, body, r.Header)
		}
	}
	for _, p := range []string{"GET /api/v1/nothing", "GET /api", "GET /_app/immutable/old.js", "POST /members", "GET /../../go.mod"} {
		method, path, _ := strings.Cut(p, " ")
		if r, body := ask(method, path, ""); r.StatusCode != 404 || !strings.Contains(body, "not_found") {
			t.Errorf("%s: %d %s", p, r.StatusCode, body)
		}
	}
	r, body := ask("GET", "/_app/immutable/start.x.js", "")
	if body != script || !r.Uncompressed || !strings.Contains(r.Header.Get("Cache-Control"), "immutable") || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("the script: %v", r.Header)
	}
	if r, _ := ask("GET", "/_app/immutable/start.x.js", r.Header.Get("ETag")); r.StatusCode != 304 {
		t.Errorf("a known file was sent again: %d", r.StatusCode)
	}
	if r, _ := ask("GET", "/openapi.json", ""); r.Header.Get("Content-Type") == "text/html; charset=utf-8" {
		t.Error("the interface hides routes")
	}
}

func TestNotBuilt(t *testing.T) {
	t.Parallel()
	a := testkit.New(t, nil, webui.New(fstest.MapFS{}))
	if r := a.Client().Get("/").Want(200); !strings.Contains(string(r.Body), "npm --prefix web") {
		t.Error(string(r.Body))
	}
}
