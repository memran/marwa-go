package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// One-time codes follow RFC 6238 with the parameters that every authenticator
// app supports.
const (
	codePeriod = 30 // seconds
	codeSkew   = 1  // periods that the clocks may differ
)

var base32Text = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTP creates a secret for an authenticator app, and the link that it
// takes as a QR code.
func NewTOTP(issuer, account string) (secret, link string) {
	b := make([]byte, sha1.Size)
	_, _ = rand.Read(b)
	secret = base32Text.EncodeToString(b)
	issuer = strings.ReplaceAll(issuer, ":", " ") // it separates the two names
	return secret, "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?secret=" + secret + "&issuer=" + url.QueryEscape(issuer)
}

// TOTP returns the code of a secret at a time.
func TOTP(secret string, at time.Time) string { return totp(secret, at.Unix()/codePeriod) }

func totp(secret string, period int64) string {
	key, _ := base32Text.DecodeString(secret)
	h := hmac.New(sha1.New, key)
	_ = binary.Write(h, binary.BigEndian, period)
	sum := h.Sum(nil)
	at := sum[len(sum)-1] & 0xF
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[at:])&0x7FFFFFFF%1_000_000)
}

// CheckTOTP returns the period that a code belongs to, or 0. Store it and pass
// it as used the next time, so that nobody can repeat a code they have seen.
func CheckTOTP(secret, code string, used int64, now time.Time) int64 {
	current := now.Unix() / codePeriod
	for p := max(current-codeSkew, used+1); p <= current+codeSkew; p++ {
		if subtle.ConstantTimeCompare([]byte(totp(secret, p)), []byte(code)) == 1 {
			return p
		}
	}
	return 0
}

// NewRecoveryCodes creates codes for people who lose their app, and the hashes
// to store.
func NewRecoveryCodes(n int) (codes []string, hashes [][]byte) {
	for range n {
		b := make([]byte, 10)
		_, _ = rand.Read(b)
		s := base32Text.EncodeToString(b)
		codes = append(codes, s[:4]+"-"+s[4:8]+"-"+s[8:12]+"-"+s[12:])
		hashes = append(hashes, HashToken(s))
	}
	return codes, hashes
}

// NormalCode removes what people add when they type a code.
func NormalCode(s string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(s))
}
