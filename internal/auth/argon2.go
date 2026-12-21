package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters used for api_key.key_hash (permission model design §5.2).
const (
	DefaultArgon2Memory      = 64 * 1024 // KiB (64 MiB)
	DefaultArgon2Iterations  = 3
	DefaultArgon2Parallelism = 2
	DefaultArgon2SaltLength  = 16
	DefaultArgon2KeyLength   = 32
)

// Bounds accepted when parsing a stored PHC string. They keep a corrupted or
// hostile key_hash row from forcing an unbounded argon2 allocation.
const (
	argon2Version        = 19
	maxArgon2Memory      = 1024 * 1024 // KiB (1 GiB)
	maxArgon2Iterations  = 64
	maxArgon2Parallelism = 64
	minArgon2SaltLength  = 8
	maxArgon2SaltLength  = 128
	minArgon2KeyLength   = 16
	maxArgon2KeyLength   = 128
)

// ErrInvalidPHC reports a malformed or unsupported argon2id PHC string.
var ErrInvalidPHC = errors.New("auth: invalid argon2id PHC string")

// Argon2Params configures an argon2id hash. Memory is expressed in KiB, the
// same unit used by the PHC string (m=65536 means 64 MiB).
type Argon2Params struct {
	Memory      uint32
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

// DefaultArgon2Params returns the parameters from the design document:
// m=65536 (64 MiB), t=3, p=2, 16-byte salt and 32-byte hash.
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		Memory:      DefaultArgon2Memory,
		Iterations:  DefaultArgon2Iterations,
		Parallelism: DefaultArgon2Parallelism,
		SaltLength:  DefaultArgon2SaltLength,
		KeyLength:   DefaultArgon2KeyLength,
	}
}

// Validate checks that the parameters are within the supported bounds.
func (p Argon2Params) Validate() error {
	switch {
	case p.Memory == 0 || p.Iterations == 0 || p.Parallelism == 0:
		return fmt.Errorf("auth: argon2 parameters must be positive (m=%d,t=%d,p=%d)", p.Memory, p.Iterations, p.Parallelism)
	case p.Memory < 8*uint32(p.Parallelism):
		return fmt.Errorf("auth: argon2 memory %d KiB is below 8*parallelism (%d KiB)", p.Memory, 8*uint32(p.Parallelism))
	case p.Memory > maxArgon2Memory:
		return fmt.Errorf("auth: argon2 memory %d KiB exceeds limit %d KiB", p.Memory, maxArgon2Memory)
	case p.Iterations > maxArgon2Iterations:
		return fmt.Errorf("auth: argon2 iterations %d exceeds limit %d", p.Iterations, maxArgon2Iterations)
	case p.Parallelism > maxArgon2Parallelism:
		return fmt.Errorf("auth: argon2 parallelism %d exceeds limit %d", p.Parallelism, maxArgon2Parallelism)
	case p.SaltLength < minArgon2SaltLength || p.SaltLength > maxArgon2SaltLength:
		return fmt.Errorf("auth: argon2 salt length %d outside [%d,%d]", p.SaltLength, minArgon2SaltLength, maxArgon2SaltLength)
	case p.KeyLength < minArgon2KeyLength || p.KeyLength > maxArgon2KeyLength:
		return fmt.Errorf("auth: argon2 key length %d outside [%d,%d]", p.KeyLength, minArgon2KeyLength, maxArgon2KeyLength)
	}
	return nil
}

// PHC is a parsed argon2id PHC string:
//
//	$argon2id$v=19$m=65536,t=3,p=2$<salt>$<hash>
//
// Salt and Hash are decoded bytes; the base64 fields use standard base64
// without padding, as required by the PHC format.
type PHC struct {
	Algorithm string
	Version   int
	Params    Argon2Params
	Salt      []byte
	Hash      []byte
}

// String renders the PHC string in the canonical parameter order m,t,p.
func (p PHC) String() string {
	alg := p.Algorithm
	if alg == "" {
		alg = "argon2id"
	}
	ver := p.Version
	if ver == 0 {
		ver = argon2Version
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		alg, ver, p.Params.Memory, p.Params.Iterations, p.Params.Parallelism,
		enc.EncodeToString(p.Salt), enc.EncodeToString(p.Hash))
}

// ParsePHC parses and validates an argon2id PHC string. Only argon2id v=19
// with the m,t,p parameters is accepted; padded base64 is rejected.
func ParsePHC(encoded string) (PHC, error) {
	if encoded == "" || !strings.HasPrefix(encoded, "$") {
		return PHC{}, fmt.Errorf("%w: missing leading $-segment", ErrInvalidPHC)
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" {
		return PHC{}, fmt.Errorf("%w: expected $argon2id$v=19$params$salt$hash", ErrInvalidPHC)
	}
	if parts[1] != "argon2id" {
		return PHC{}, fmt.Errorf("%w: unsupported algorithm %q", ErrInvalidPHC, parts[1])
	}
	if !strings.HasPrefix(parts[2], "v=") {
		return PHC{}, fmt.Errorf("%w: missing version segment", ErrInvalidPHC)
	}
	ver, err := strconv.Atoi(strings.TrimPrefix(parts[2], "v="))
	if err != nil || ver != argon2Version {
		return PHC{}, fmt.Errorf("%w: unsupported version %q", ErrInvalidPHC, parts[2])
	}
	params := Argon2Params{}
	seen := make(map[string]bool, 3)
	for _, kv := range strings.Split(parts[3], ",") {
		key, val, ok := strings.Cut(kv, "=")
		if !ok || key == "" || val == "" {
			return PHC{}, fmt.Errorf("%w: malformed parameter %q", ErrInvalidPHC, kv)
		}
		if seen[key] {
			return PHC{}, fmt.Errorf("%w: duplicate parameter %q", ErrInvalidPHC, key)
		}
		seen[key] = true
		switch key {
		case "m":
			n, err := strconv.ParseUint(val, 10, 32)
			if err != nil {
				return PHC{}, fmt.Errorf("%w: invalid m parameter %q", ErrInvalidPHC, val)
			}
			params.Memory = uint32(n)
		case "t":
			n, err := strconv.ParseUint(val, 10, 32)
			if err != nil {
				return PHC{}, fmt.Errorf("%w: invalid t parameter %q", ErrInvalidPHC, val)
			}
			params.Iterations = uint32(n)
		case "p":
			n, err := strconv.ParseUint(val, 10, 8)
			if err != nil {
				return PHC{}, fmt.Errorf("%w: invalid p parameter %q", ErrInvalidPHC, val)
			}
			params.Parallelism = uint8(n)
		default:
			return PHC{}, fmt.Errorf("%w: unsupported parameter %q", ErrInvalidPHC, key)
		}
	}
	if !seen["m"] || !seen["t"] || !seen["p"] {
		return PHC{}, fmt.Errorf("%w: params must include m, t and p", ErrInvalidPHC)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return PHC{}, fmt.Errorf("%w: invalid salt encoding", ErrInvalidPHC)
	}
	hash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(hash) == 0 {
		return PHC{}, fmt.Errorf("%w: invalid hash encoding", ErrInvalidPHC)
	}
	params.SaltLength = uint32(len(salt))
	params.KeyLength = uint32(len(hash))
	if err := params.Validate(); err != nil {
		return PHC{}, fmt.Errorf("%w: %v", ErrInvalidPHC, err)
	}
	return PHC{Algorithm: "argon2id", Version: ver, Params: params, Salt: salt, Hash: hash}, nil
}

// HashArgon2id hashes secret with a fresh random salt and returns a PHC string.
func HashArgon2id(secret []byte, params Argon2Params) (string, error) {
	return HashArgon2idWithRand(secret, params, rand.Reader)
}

// HashArgon2idWithRand is HashArgon2id with an explicit randomness source.
// It is primarily useful for deterministic tests; pass nil to use crypto/rand.
func HashArgon2idWithRand(secret []byte, params Argon2Params, r io.Reader) (string, error) {
	if err := params.Validate(); err != nil {
		return "", err
	}
	if r == nil {
		r = rand.Reader
	}
	salt := make([]byte, params.SaltLength)
	if _, err := io.ReadFull(r, salt); err != nil {
		return "", fmt.Errorf("auth: read argon2 salt: %w", err)
	}
	key := argon2.IDKey(secret, salt, params.Iterations, params.Memory, params.Parallelism, params.KeyLength)
	phc := PHC{Algorithm: "argon2id", Version: argon2Version, Params: params, Salt: salt, Hash: key}
	return phc.String(), nil
}

// VerifyArgon2id checks secret against a PHC string. A well-formed PHC whose
// hash does not match returns (false, nil); a malformed PHC returns an error.
func VerifyArgon2id(secret []byte, encoded string) (bool, error) {
	phc, err := ParsePHC(encoded)
	if err != nil {
		return false, err
	}
	key := argon2.IDKey(secret, phc.Salt, phc.Params.Iterations, phc.Params.Memory, phc.Params.Parallelism, uint32(len(phc.Hash)))
	return subtle.ConstantTimeCompare(key, phc.Hash) == 1, nil
}
