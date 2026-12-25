// Package webui serves a web interface that is built into the binary: the
// output of Vite and the like, with one page that shows all addresses.
//
//	webui.New(web.Files())
package webui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/router"
)

type file struct {
	kind, tag   string
	plain, gzip []byte // gzip is nil if it does not help
}

// Module serves the files.
type Module struct {
	source fs.FS
	files  map[string]file
}

// New creates the module. files has index.html at its root; without one, a
// page explains how to build the interface.
func New(files fs.FS) *Module { return &Module{source: files} }

func (*Module) Name() string { return "webui" }

// Systems disagree about some of these, so they are fixed.
var kinds = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".json": "application/json",
	".svg": "image/svg+xml", ".png": "image/png", ".ico": "image/x-icon", ".woff2": "font/woff2", ".webmanifest": "application/manifest+json", ".txt": "text/plain; charset=utf-8",
}

const index = "index.html"

func (m *Module) Register(a *app.App) error {
	m.files = map[string]file{}
	err := fs.WalkDir(m.source, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(m.source, name)
		if err != nil {
			return err
		}
		m.files[name], err = prepare(name, b)
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, ok := m.files[index]; !ok {
		a.Log.Warn("the web interface is not built; run: npm --prefix web ci, and: npm --prefix web run build")
		if m.files[index], err = prepare(index, []byte(notBuilt)); err != nil {
			return err
		}
	}
	if a.Router.Fallback != nil {
		return errors.New("something else answers unknown addresses already")
	}
	a.Router.Fallback = m.serve
	return nil
}

func prepare(name string, b []byte) (file, error) {
	f := file{kind: kinds[path.Ext(name)], plain: b}
	if f.kind == "" {
		f.kind = mime.TypeByExtension(path.Ext(name))
	}
	if f.kind == "" {
		f.kind = http.DetectContentType(b)
	}
	sum := sha256.Sum256(b)
	f.tag = hex.EncodeToString(sum[:10])
	var packed bytes.Buffer
	w, err := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	if err != nil {
		return f, err
	}
	if _, err := w.Write(b); err != nil {
		return f, err
	}
	if err := w.Close(); err != nil {
		return f, err
	}
	if packed.Len() < len(b)*9/10 {
		f.gzip = packed.Bytes()
	}
	return f, nil
}

// serve answers addresses without a route.
func (m *Module) serve(c *router.Context) error {
	name := strings.TrimPrefix(path.Clean(c.Request.URL.Path), "/")
	f, found := m.files[name]
	if !found {
		// Programs that use a wrong address of the API need an error, not a page.
		get := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead
		if !get || name == "api" || strings.HasPrefix(name, "api/") || path.Ext(name) != "" {
			return apperr.NotFound("there is nothing at this address")
		}
		name, f = index, m.files[index]
	}
	h := c.Writer.Header()
	h.Set("Content-Type", f.kind)
	h.Set("Vary", "Accept-Encoding")
	h.Set("Cache-Control", "no-cache")
	if strings.Contains(name, "/immutable/") { // names that change with the content
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if name == index {
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("Referrer-Policy", "same-origin") // addresses can have tokens
	}
	body, tag := f.plain, f.tag
	if f.gzip != nil && strings.Contains(c.Request.Header.Get("Accept-Encoding"), "gzip") {
		body, tag = f.gzip, f.tag+"-gz"
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("ETag", `"`+tag+`"`)
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, bytes.NewReader(body))
	return nil
}

const notBuilt = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Almost there</title>
<style>body{font:16px/1.6 system-ui,sans-serif;max-width:40rem;margin:15vh auto;padding:0 1rem}pre{background:#8882;padding:1rem;border-radius:8px}:root{color-scheme:light dark}</style>
<h1>The web interface is not built yet</h1><p>The API is running. Run these in the directory of the project, then start it again:</p>
<pre>npm --prefix web ci
npm --prefix web run build
go run .</pre></html>`
