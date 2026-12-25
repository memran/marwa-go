// Package security has the building blocks that need care: sealed secrets,
// random tokens, password hashes, one-time codes, rate limits and an HTTP
// client for addresses that users choose.
package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/memran/marwa-go/apperr"
)

// Sealer encrypts with AES-256-GCM what must be stored recoverably. Several
// keys allow rotation: the first seals, all of them open.
type Sealer struct {
	keys []sealKey
	root []byte
}

type sealKey struct {
	id   [4]byte
	aead cipher.AEAD
}

var errKey = errors.New("security: a key must be 64 hexadecimal characters; create one with: marwa key")

// NewSealer takes keys from NewKey, separated by commas, the newest first.
func NewSealer(keys string) (*Sealer, error) {
	s := &Sealer{}
	for k := range strings.SplitSeq(keys, ",") {
		b, err := hex.DecodeString(strings.TrimSpace(k))
		if err != nil || len(b) != 32 {
			return nil, errKey
		}
		block, err := aes.NewCipher(b)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, err
		}
		id := sha256.Sum256(append([]byte("key id "), b...))
		s.keys = append(s.keys, sealKey{[4]byte(id[:4]), aead})
		if s.root == nil {
			s.root = b
		}
	}
	return s, nil
}

// NewKey creates a key for NewSealer.
func NewKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Seal encrypts a secret. context binds it to its place of use, for example
// "webhook/ID", so that it cannot be moved to another.
func (s *Sealer) Seal(secret, context string) []byte {
	k := s.keys[0]
	return k.aead.Seal(k.id[:], nil, []byte(secret), []byte(context))
}

// Open decrypts a sealed secret.
func (s *Sealer) Open(sealed []byte, context string) (string, error) {
	for _, k := range s.keys {
		if len(sealed) > 4 && [4]byte(sealed[:4]) == k.id {
			if b, err := k.aead.Open(nil, nil, sealed[4:], []byte(context)); err == nil {
				return string(b), nil
			}
		}
	}
	return "", errors.New("security: the secret cannot be opened with these keys")
}

// Derive makes a key for another purpose out of the newest key.
func (s *Sealer) Derive(purpose string) []byte {
	b, err := hkdf.Key(sha256.New, s.root, nil, purpose, 32)
	if err != nil {
		panic(err) // the length is valid
	}
	return b
}

// NewToken creates a random secret and the hash to store. Random secrets need
// no salt or stretching.
func NewToken(prefix string) (token string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token = prefix + base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token)
}

// HashToken returns what is stored of a token.
func HashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

const (
	minPassword = 12
	maxPassword = 72 // bcrypt ignores the rest
	bcryptCost  = 12
	maxHashing  = 4 // at a time; each takes a core for a while
)

var (
	hashing = make(chan struct{}, maxHashing)
	// nobody is compared for unknown users, so that they take as long as others.
	nobody = []byte("$2a$12$R9h/cIPz0gi.URNNX3kh2OPST9/PgBkqquzi.Ss7KIUgO2t0jWMUW")
)

// HashPassword checks the length of a password and hashes it.
func HashPassword(password string) (string, error) {
	if len(password) < minPassword || len(password) > maxPassword {
		return "", apperr.InvalidFields(map[string]string{"password": "must have 12 to 72 characters"})
	}
	hashing <- struct{}{}
	defer func() { <-hashing }()
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(b), err
}

// CheckPassword compares a password with a hash, which is empty if there is no
// such user.
func CheckPassword(hash, password string) bool {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	if hash == "" {
		_ = bcrypt.CompareHashAndPassword(nobody, []byte(password))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
