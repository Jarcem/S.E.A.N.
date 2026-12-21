package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// API key format constants (permission model design §5.1):
//
//	sean_<kid>.<secret>
//
// kid is the base64url (unpadded) encoding of 16 random bytes and secret is
// the base64url (unpadded) encoding of 32 random bytes.
const (
	APIKeyPrefix       = "sean_"
	APIKeyKIDBytes     = 16
	APIKeySecretBytes  = 32
	APIKeyKIDLength    = (APIKeyKIDBytes*8 + 5) / 6    // 22
	APIKeySecretLength = (APIKeySecretBytes*8 + 5) / 6 // 43

	// KeyHashFingerprintLen is the number of hex characters of the SHA-256
	// lookup fingerprint kept at the start of api_key.key_hash.
	KeyHashFingerprintLen = 16
)

var (
	// ErrInvalidAPIKey reports a malformed API key.
	ErrInvalidAPIKey = errors.New("auth: invalid API key")
	// ErrInvalidKeyHash reports a malformed api_key.key_hash value.
	ErrInvalidKeyHash = errors.New("auth: invalid key hash")
)

// APIKey is a generated or parsed API key. The caller must treat Raw and
// Secret as secrets: return Raw to the creator once and never persist or log
// them. KID is public and safe to show or audit.
type APIKey struct {
	Raw    string // complete plaintext key: sean_<kid>.<secret>
	KID    string // 22-char base64url public key id
	Secret string // 43-char base64url secret
}

// String implements fmt.Stringer with a redacted representation so that
// accidental logging of an APIKey value cannot leak the secret. Use Raw when
// the plaintext key is actually needed.
func (k APIKey) String() string {
	if k.KID == "" {
		return APIKeyPrefix + "<redacted>"
	}
	return APIKeyPrefix + k.KID + ".<redacted>"
}

// GenerateAPIKey returns a new random API key in the format
// sean_<kid>.<secret> using crypto/rand.
func GenerateAPIKey() (APIKey, error) {
	return GenerateAPIKeyWithRand(rand.Reader)
}

// GenerateAPIKeyWithRand is GenerateAPIKey with an explicit randomness source.
// It is primarily useful for deterministic tests; pass nil to use crypto/rand.
func GenerateAPIKeyWithRand(r io.Reader) (APIKey, error) {
	if r == nil {
		r = rand.Reader
	}
	buf := make([]byte, APIKeyKIDBytes+APIKeySecretBytes)
	if _, err := io.ReadFull(r, buf); err != nil {
		return APIKey{}, fmt.Errorf("auth: generate API key: %w", err)
	}
	kid := base64.RawURLEncoding.EncodeToString(buf[:APIKeyKIDBytes])
	secret := base64.RawURLEncoding.EncodeToString(buf[APIKeyKIDBytes:])
	return APIKey{
		Raw:    APIKeyPrefix + kid + "." + secret,
		KID:    kid,
		Secret: secret,
	}, nil
}

// ParseAPIKey validates an API key and splits it into its parts. It rejects
// non-canonical encodings (padding, wrong lengths, stray separators and
// surrounding whitespace).
func ParseAPIKey(raw string) (APIKey, error) {
	if !strings.HasPrefix(raw, APIKeyPrefix) {
		return APIKey{}, fmt.Errorf("%w: missing %q prefix", ErrInvalidAPIKey, APIKeyPrefix)
	}
	body := raw[len(APIKeyPrefix):]
	kid, secret, ok := strings.Cut(body, ".")
	if !ok || kid == "" || secret == "" || strings.Contains(secret, ".") {
		return APIKey{}, fmt.Errorf("%w: expected sean_<kid>.<secret>", ErrInvalidAPIKey)
	}
	if err := validateKeyPart("kid", kid, APIKeyKIDBytes); err != nil {
		return APIKey{}, err
	}
	if err := validateKeyPart("secret", secret, APIKeySecretBytes); err != nil {
		return APIKey{}, err
	}
	return APIKey{Raw: raw, KID: kid, Secret: secret}, nil
}

func validateKeyPart(name, part string, wantBytes int) error {
	decoded, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return fmt.Errorf("%w: %s is not unpadded base64url: %v", ErrInvalidAPIKey, name, err)
	}
	if len(decoded) != wantBytes || base64.RawURLEncoding.EncodeToString(decoded) != part {
		return fmt.Errorf("%w: %s must decode to %d bytes", ErrInvalidAPIKey, name, wantBytes)
	}
	return nil
}

// Fingerprint returns the 16-hex-character lookup fingerprint of a raw key:
// the first 8 bytes of SHA-256(raw_key), hex encoded.
func Fingerprint(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return hex.EncodeToString(sum[:KeyHashFingerprintLen/2])
}

// KeyHashLookupPattern returns the SQL LIKE pattern for finding candidate
// api_key rows by fingerprint: "<fp>:%". The leading fingerprint keeps the
// lookup sargable on the key_hash index.
func KeyHashLookupPattern(rawKey string) string {
	return Fingerprint(rawKey) + ":%"
}

// KeyHash is a parsed api_key.key_hash value:
//
//	<16 hex fingerprint>:<argon2id PHC string>
type KeyHash struct {
	Fingerprint string
	PHC         PHC
}

// String renders the key hash stored in api_key.key_hash.
func (k KeyHash) String() string {
	return k.Fingerprint + ":" + k.PHC.String()
}

// ParseKeyHash parses the api_key.key_hash storage format. The fingerprint
// must be exactly 16 hex characters and the remainder a valid argon2id PHC
// string. Fingerprint hex is normalized to lower case.
func ParseKeyHash(stored string) (KeyHash, error) {
	fp, phcStr, ok := strings.Cut(stored, ":")
	if !ok {
		return KeyHash{}, fmt.Errorf("%w: missing fingerprint separator", ErrInvalidKeyHash)
	}
	if len(fp) != KeyHashFingerprintLen {
		return KeyHash{}, fmt.Errorf("%w: fingerprint must be %d hex characters", ErrInvalidKeyHash, KeyHashFingerprintLen)
	}
	decoded, err := hex.DecodeString(fp)
	if err != nil || len(decoded) != KeyHashFingerprintLen/2 {
		return KeyHash{}, fmt.Errorf("%w: fingerprint is not valid hex", ErrInvalidKeyHash)
	}
	phc, err := ParsePHC(phcStr)
	if err != nil {
		return KeyHash{}, fmt.Errorf("%w: %w", ErrInvalidKeyHash, err)
	}
	return KeyHash{Fingerprint: strings.ToLower(fp), PHC: phc}, nil
}

// HashAPIKey builds the api_key.key_hash value for rawKey using the default
// argon2id parameters: <fingerprint>:<phc>.
func HashAPIKey(rawKey string) (string, error) {
	return HashAPIKeyWithParams(rawKey, DefaultArgon2Params())
}

// HashAPIKeyWithParams is HashAPIKey with custom argon2id parameters.
func HashAPIKeyWithParams(rawKey string, params Argon2Params) (string, error) {
	return HashAPIKeyWithRand(rawKey, params, rand.Reader)
}

// HashAPIKeyWithRand is HashAPIKeyWithParams with an explicit randomness
// source (for deterministic tests); pass nil to use crypto/rand.
func HashAPIKeyWithRand(rawKey string, params Argon2Params, r io.Reader) (string, error) {
	phc, err := HashArgon2idWithRand([]byte(rawKey), params, r)
	if err != nil {
		return "", err
	}
	return Fingerprint(rawKey) + ":" + phc, nil
}

// VerifyAPIKey checks rawKey against a stored api_key.key_hash value. A
// mismatching key (including a fingerprint mismatch) returns (false, nil); a
// malformed stored hash returns an error.
func VerifyAPIKey(rawKey, stored string) (bool, error) {
	parsed, err := ParseKeyHash(stored)
	if err != nil {
		return false, err
	}
	if subtle.ConstantTimeCompare([]byte(parsed.Fingerprint), []byte(Fingerprint(rawKey))) != 1 {
		return false, nil
	}
	return VerifyArgon2id([]byte(rawKey), parsed.PHC.String())
}
