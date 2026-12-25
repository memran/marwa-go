package router

import (
	"context"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/validation"
)

type contextKey struct{}

// Context is one request. It is also a context.Context, which ends with the
// request; do not keep it for longer.
type Context struct {
	Request *http.Request
	Writer  http.ResponseWriter
	Route   *Route // nil in global middleware until the route is known

	id     string
	router *Router
	err    error
}

func (c *Context) Deadline() (time.Time, bool) { return c.Request.Context().Deadline() }
func (c *Context) Done() <-chan struct{}       { return c.Request.Context().Done() }
func (c *Context) Err() error                  { return c.Request.Context().Err() }
func (c *Context) Value(key any) any           { return c.Request.Context().Value(key) }

// SetContext replaces the context of the request, which has to be derived from
// the present one.
func (c *Context) SetContext(ctx context.Context) { c.Request = c.Request.WithContext(ctx) }

// RequestID identifies the request in logs and answers.
func (c *Context) RequestID() string { return c.id }

// Param returns a part of the path.
func (c *Context) Param(name string) string { return c.Request.PathValue(name) }

// Query returns a parameter behind the question mark.
func (c *Context) Query(name string) string { return c.Request.URL.Query().Get(name) }

// IP returns the address of the caller.
func (c *Context) IP() netip.Addr {
	if c.router.TrustProxy {
		if list := c.Request.Header.Values("X-Forwarded-For"); len(list) > 0 { // the last entry is the one our proxy added
			parts := strings.Split(list[len(list)-1], ",")
			if ip, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
				return ip.Unmap()
			}
		}
	}
	host, _, _ := net.SplitHostPort(c.Request.RemoteAddr)
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap()
}

// Secure reports whether the caller uses HTTPS.
func (c *Context) Secure() bool {
	return c.Request.TLS != nil || c.router.TrustProxy && c.Request.Header.Get("X-Forwarded-Proto") == "https"
}

// Bind fills a pointer to a struct and validates it. The body has to be JSON
// without unknown fields; fields tagged path:"id" or query:"limit" come from
// the address instead, whatever the body says.
func (c *Context) Bind(target any) error {
	v := reflect.ValueOf(target).Elem()
	if v.Kind() == reflect.Struct && v.NumField() == 0 {
		return nil
	}
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodDelete && c.Request.ContentLength != 0 {
		// Asking for the type also stops forms of other websites.
		if t, _, _ := mime.ParseMediaType(c.Request.Header.Get("Content-Type")); t != "application/json" {
			return apperr.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "the request body has to be application/json")
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, c.router.MaxBody))
		d.DisallowUnknownFields()
		if err := d.Decode(target); err != nil && !errors.Is(err, io.EOF) {
			return bodyError(err)
		}
		if _, err := d.Token(); !errors.Is(err, io.EOF) {
			return apperr.Invalid("the request body has data after the JSON object")
		}
	}
	if v.Kind() == reflect.Struct {
		if err := c.bindAddress(v); err != nil {
			return err
		}
	}
	return validation.Struct(target)
}

func bodyError(err error) error {
	if e, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return apperr.New(http.StatusRequestEntityTooLarge, "too_large", "the request body is larger than %d bytes", e.Limit)
	}
	if e, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && e.Field != "" {
		return apperr.InvalidFields(map[string]string{e.Field: "must not be a JSON " + e.Value})
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return apperr.Invalid("there is no field %s", name)
	}
	return apperr.Invalid("the request body is not valid JSON")
}

func (c *Context) bindAddress(v reflect.Value) error {
	query := c.Request.URL.Query()
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			if err := c.bindAddress(v.Field(i)); err != nil {
				return err
			}
			continue
		}
		name, value := f.Tag.Get("path"), ""
		if name != "" {
			value = c.Param(name)
		} else if name = f.Tag.Get("query"); name != "" {
			value = query.Get(name)
		} else {
			continue
		}
		v.Field(i).SetZero() // the body must not decide
		if value == "" {
			continue
		}
		if err := setText(v.Field(i), value); err != nil {
			return apperr.InvalidFields(map[string]string{name: err.Error()})
		}
	}
	return nil
}

func setText(v reflect.Value, s string) error {
	if v.Kind() == reflect.Pointer {
		v.Set(reflect.New(v.Type().Elem()))
		v = v.Elem()
	}
	if u, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok {
		if u.UnmarshalText([]byte(s)) != nil {
			return errors.New("is not valid")
		}
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return errors.New("must be true or false")
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(s, 10, v.Type().Bits())
		if err != nil {
			return errors.New("must be a whole number")
		}
		v.SetInt(n)
	default:
		return fmt.Errorf("cannot be read into %s", v.Type())
	}
	return nil
}

// JSON answers with a value.
func (c *Context) JSON(status int, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err // nothing was sent yet, so the caller learns of it
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(status)
	_, _ = c.Writer.Write(append(b, '\n')) // fails only if the caller has gone
	return nil
}

// Stream answers with server-sent events until f returns. ctx ends when the
// caller leaves or the server stops.
func (c *Context) Stream(f func(ctx context.Context, send func(event string, data any) error) error) error {
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	go func() {
		select {
		case <-c.router.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	rc := http.NewResponseController(c.Writer)
	_ = rc.SetWriteDeadline(time.Time{})
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return err
	}
	err := f(ctx, func(event string, data any) error {
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return err
		}
		return rc.Flush()
	})
	if ctx.Err() != nil {
		return nil // the normal end of a stream
	}
	return err
}

// Problem is the body of every error.
type Problem struct {
	Error struct {
		Code      string            `json:"code"`
		Message   string            `json:"message"`
		Fields    map[string]string `json:"fields,omitempty"`
		RequestID string            `json:"request_id"`
	} `json:"error"`
}

// fail answers with an error.
func (c *Context) fail(err error) {
	if c.router.Explain != nil {
		err = c.router.Explain(err)
	}
	e, ok := errors.AsType[*apperr.Error](err)
	if !ok {
		if c.Request.Context().Err() != nil && errors.Is(err, context.Canceled) {
			e = apperr.New(499, "canceled", "the request was canceled")
		} else {
			c.router.Log.ErrorContext(c, "request failed", "method", c.Request.Method, "path", c.Request.URL.Path, "error", err)
			e = apperr.New(http.StatusInternalServerError, "internal", "internal error; please report the request ID")
		}
	}
	if rec, ok := c.Writer.(*recorder); ok && rec.status != 0 {
		return // too late for another answer
	}
	var p Problem
	p.Error.Code, p.Error.Message, p.Error.Fields, p.Error.RequestID = e.Code, e.Message, e.Fields, c.id
	_ = c.JSON(e.Status, p)
}

// AccessLog writes a line for every request. Use it with After.
func AccessLog(log *slog.Logger) func(*Context, int, time.Duration, error) {
	return func(c *Context, status int, took time.Duration, _ error) {
		log.InfoContext(c, "request", "method", c.Request.Method, "path", c.Request.URL.Path, "status", status, "ms", took.Milliseconds(), "ip", c.IP().String())
	}
}
