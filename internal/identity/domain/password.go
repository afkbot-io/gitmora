package domain

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

var ErrPasswordRate = errors.New("password login attempt limit reached")

const (
	MinPasswordCharacters = 15
	MaxPasswordBytes      = 1024
	PasswordSession       = 8 * time.Hour
	passwordSaltBytes     = 16
	passwordHashBytes     = 32
	passwordFormat        = 1
	passwordDigestBytes   = 1 + passwordSaltBytes + passwordHashBytes
)

type PasswordCredential struct {
	UserID  string
	Version int64
	Digest  []byte `json:"-"`
}

func NewPasswordDigest(password []byte) ([]byte, error) {
	if len(password) > MaxPasswordBytes || !utf8.Valid(password) || utf8.RuneCount(password) < MinPasswordCharacters {
		return nil, ErrInvalid
	}
	digest := make([]byte, passwordDigestBytes)
	digest[0] = passwordFormat
	salt := digest[1 : 1+passwordSaltBytes]
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	copy(digest[1+passwordSaltBytes:], derivePassword(password, salt))
	return digest, nil
}

func ValidPasswordDigest(digest []byte) bool {
	return len(digest) == passwordDigestBytes && digest[0] == passwordFormat
}

// VerifyPassword performs the same derivation for absent and present credentials.
func VerifyPassword(password, digest []byte) bool {
	valid := ValidPasswordDigest(digest)
	if !valid {
		digest = make([]byte, passwordDigestBytes)
	}
	salt := digest[1 : 1+passwordSaltBytes]
	return subtle.ConstantTimeCompare(digest[1+passwordSaltBytes:], derivePassword(password, salt)) == 1 && valid
}

func derivePassword(password, salt []byte) []byte {
	return argon2.IDKey(password, salt, 2, 19*1024, 1, passwordHashBytes)
}

func (c Config) PasswordFingerprint() string {
	if !c.PasswordEnabled {
		return ""
	}
	return Hash([]byte("gitmora-password-browser-v1\x00" + c.PublicURL))
}
