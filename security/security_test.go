package security

import (
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/memran/marwa-go/cache"
)

func TestSealer(t *testing.T) {
	old, young := NewKey(), NewKey()
	a, err := NewSealer(old)
	if err != nil {
		t.Fatal(err)
	}
	sealed := a.Seal("hello", "here")
	b, err := NewSealer(young + ", " + old)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := b.Open(sealed, "here"); err != nil || s != "hello" {
		t.Error(s, err)
	}
	if _, err := b.Open(sealed, "there"); err == nil {
		t.Error("a secret can be moved")
	}
	if _, err := a.Open(b.Seal("x", ""), ""); err == nil {
		t.Error("the new key does not seal")
	}
	sealed[len(sealed)-1]++
	if _, err := b.Open(sealed, "here"); err == nil {
		t.Error("a changed secret was opened")
	}
	if _, err := b.Open(nil, ""); err == nil {
		t.Error("nothing was opened")
	}
	if _, err := NewSealer("short"); err == nil {
		t.Error("a short key was accepted")
	}
}

func TestTOTP(t *testing.T) {
	// The test vectors of RFC 6238, of which the last 6 digits count.
	secret := base32Text.EncodeToString([]byte("12345678901234567890"))
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 2000000000: "279037"} {
		now := time.Unix(at, 0)
		if got := TOTP(secret, now); got != want {
			t.Errorf("at %d: %s, want %s", at, got, want)
		}
		used := CheckTOTP(secret, want, 0, now)
		if used == 0 || CheckTOTP(secret, want, used, now) != 0 {
			t.Error("a code is refused, or accepted twice")
		}
		if CheckTOTP(secret, want, 0, now.Add(2*time.Minute)) != 0 {
			t.Error("an old code is accepted")
		}
	}
}

func TestPasswords(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil || !CheckPassword(h, "correct horse battery") || CheckPassword(h, "wrong") || CheckPassword("", "correct horse battery") {
		t.Error(err)
	}
	if _, err := HashPassword("short"); err == nil {
		t.Error("a short password was accepted")
	}
	// Unknown users must take as long as others.
	start := time.Now()
	CheckPassword("", "x")
	if time.Since(start) < 20*time.Millisecond {
		t.Error("the comparison for unknown users is too quick")
	}
}

func TestLimiterAndGuard(t *testing.T) {
	c := cache.NewMemory(100)
	l, allowed := Limiter{c}, 0
	for range 10 {
		if ok, wait := l.Allow(t.Context(), "k", 3, time.Hour); ok {
			allowed++
		} else if wait <= 0 {
			t.Error("no time to wait")
		}
	}
	if allowed != 3 && allowed != 6 { // 6 if an hour has just begun
		t.Error(allowed)
	}
	g := Guard{c, "login", 2, 200 * time.Millisecond}
	g.Failure(t.Context(), "a")
	if g.Blocked(t.Context(), "a") {
		t.Error("blocked too early")
	}
	g.Failure(t.Context(), "a")
	if !g.Blocked(t.Context(), "a") || g.Blocked(t.Context(), "b") {
		t.Error("not blocked, or somebody else is")
	}
	time.Sleep(250 * time.Millisecond)
	if g.Blocked(t.Context(), "a") {
		t.Error("blocked for too long")
	}
}

func TestPublicClient(t *testing.T) {
	for ip, want := range map[string]bool{"8.8.8.8": true, "127.0.0.1": false, "10.1.1.1": false, "169.254.169.254": false, "::1": false, "::ffff:10.0.0.1": false, "100.64.1.1": false, "2606:4700::1111": true, "fd00::1": false, "64:ff9b::a00:1": false} {
		if Public(netip.MustParseAddr(ip)) != want {
			t.Error(ip)
		}
	}
	s := httptest.NewServer(nil)
	defer s.Close()
	if _, err := PublicClient(time.Second, false).Get(s.URL); err == nil {
		t.Error("a private address was reached")
	}
	if r, err := PublicClient(time.Second, true).Get(s.URL); err != nil {
		t.Error(err)
	} else {
		r.Body.Close()
	}
	for _, u := range []string{"ftp://x", "https://u:p@x", "x", "javascript:1"} {
		if CheckURL(u) == nil {
			t.Error("accepted", u)
		}
	}
}
