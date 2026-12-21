package auth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"testing"
)

// testArgon2Params keeps the test suite fast; the real defaults (64 MiB,
// t=3, p=2) are exercised separately.
func testArgon2Params() Argon2Params {
	return Argon2Params{Memory: 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}
}

func mustGenerateAPIKey(t *testing.T) APIKey {
	t.Helper()
	k, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	return k
}

func TestGenerateAPIKey(t *testing.T) {
	pattern := regexp.MustCompile(`^sean_[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}$`)
	seen := make(map[string]bool)
	for i := 0; i < 32; i++ {
		k := mustGenerateAPIKey(t)
		if !pattern.MatchString(k.Raw) {
			t.Fatalf("key %q does not match sean_<kid>.<secret>", k.Raw)
		}
		if k.Raw != APIKeyPrefix+k.KID+"."+k.Secret {
			t.Fatalf("raw key %q is not composed of KID and Secret", k.Raw)
		}
		if len(k.KID) != APIKeyKIDLength || len(k.Secret) != APIKeySecretLength {
			t.Fatalf("unexpected part lengths kid=%d secret=%d", len(k.KID), len(k.Secret))
		}
		kidBytes, err := base64.RawURLEncoding.DecodeString(k.KID)
		if err != nil || len(kidBytes) != APIKeyKIDBytes {
			t.Fatalf("kid %q decodes to %d bytes (err=%v), want %d", k.KID, len(kidBytes), err, APIKeyKIDBytes)
		}
		secretBytes, err := base64.RawURLEncoding.DecodeString(k.Secret)
		if err != nil || len(secretBytes) != APIKeySecretBytes {
			t.Fatalf("secret decodes to %d bytes (err=%v), want %d", len(secretBytes), err, APIKeySecretBytes)
		}
		if strings.ContainsAny(k.KID+k.Secret, "=+/") {
			t.Fatalf("key parts must be unpadded base64url: %q %q", k.KID, k.Secret)
		}
		if strings.Contains(k.String(), k.Secret) || !strings.Contains(k.String(), k.KID) {
			t.Fatalf("String() must redact the secret and keep the kid: %q", k.String())
		}
		parsed, err := ParseAPIKey(k.Raw)
		if err != nil {
			t.Fatalf("ParseAPIKey(%q): %v", k.Raw, err)
		}
		if parsed != k {
			t.Fatalf("ParseAPIKey round trip mismatch: got %+v want %+v", parsed, k)
		}
		if seen[k.Raw] {
			t.Fatalf("duplicate key generated: %q", k.Raw)
		}
		seen[k.Raw] = true
	}
}

func TestGenerateAPIKeyWithRand(t *testing.T) {
	buf := make([]byte, APIKeyKIDBytes+APIKeySecretBytes)
	for i := range buf {
		buf[i] = byte(i)
	}
	k, err := GenerateAPIKeyWithRand(bytes.NewReader(buf))
	if err != nil {
		t.Fatalf("GenerateAPIKeyWithRand: %v", err)
	}
	if want := base64.RawURLEncoding.EncodeToString(buf[:APIKeyKIDBytes]); k.KID != want {
		t.Fatalf("KID = %q, want %q", k.KID, want)
	}
	if want := base64.RawURLEncoding.EncodeToString(buf[APIKeyKIDBytes:]); k.Secret != want {
		t.Fatalf("Secret = %q, want %q", k.Secret, want)
	}
	if _, err := GenerateAPIKeyWithRand(bytes.NewReader(buf[:len(buf)-1])); err == nil {
		t.Fatal("GenerateAPIKeyWithRand with a short reader must fail")
	}
}

func TestParseAPIKeyTable(t *testing.T) {
	kid := base64.RawURLEncoding.EncodeToString(make([]byte, APIKeyKIDBytes))
	secret := base64.RawURLEncoding.EncodeToString(make([]byte, APIKeySecretBytes))
	valid := APIKeyPrefix + kid + "." + secret
	kid15 := base64.RawURLEncoding.EncodeToString(make([]byte, 15))
	kid17 := base64.RawURLEncoding.EncodeToString(make([]byte, 17))
	secret31 := base64.RawURLEncoding.EncodeToString(make([]byte, 31))
	secret33 := base64.RawURLEncoding.EncodeToString(make([]byte, 33))
	badKid := "!" + kid[1:]
	paddedKid := base64.URLEncoding.EncodeToString(make([]byte, APIKeyKIDBytes))

	cases := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"valid", valid, false},
		{"empty", "", true},
		{"prefix only", APIKeyPrefix, true},
		{"no dot", APIKeyPrefix + kid, true},
		{"no kid", APIKeyPrefix + "." + secret, true},
		{"no secret", APIKeyPrefix + kid + ".", true},
		{"two dots", APIKeyPrefix + kid + "." + secret + "." + secret, true},
		{"wrong prefix", "bear" + valid[4:], true},
		{"uppercase prefix", "SEAN_" + kid + "." + secret, true},
		{"bearer prefix", "Bearer " + valid, true},
		{"trailing newline", valid + "\n", true},
		{"leading space", " " + valid, true},
		{"trailing space", valid + " ", true},
		{"kid 15 bytes", APIKeyPrefix + kid15 + "." + secret, true},
		{"kid 17 bytes", APIKeyPrefix + kid17 + "." + secret, true},
		{"secret 31 bytes", APIKeyPrefix + kid + "." + secret31, true},
		{"secret 33 bytes", APIKeyPrefix + kid + "." + secret33, true},
		{"invalid kid char", APIKeyPrefix + badKid + "." + secret, true},
		{"padded kid", APIKeyPrefix + paddedKid + "." + secret, true},
		{"padded secret", APIKeyPrefix + kid + "." + secret + "=", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseAPIKey(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseAPIKey(%q) succeeded, want error", tc.raw)
				}
				if !errors.Is(err, ErrInvalidAPIKey) {
					t.Fatalf("error %v does not wrap ErrInvalidAPIKey", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseAPIKey(%q): %v", tc.raw, err)
			}
			if got.Raw != tc.raw || got.KID != kid || got.Secret != secret {
				t.Fatalf("ParseAPIKey(%q) = %+v", tc.raw, got)
			}
		})
	}
}

func TestFingerprint(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"sean_example", "357794c29d8458e9"},
		{"sean_test_key", "cdea8191f0d3f2c8"},
		{"hello", "2cf24dba5fb0a30e"},
	}
	for _, tc := range cases {
		if got := Fingerprint(tc.raw); got != tc.want {
			t.Errorf("Fingerprint(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	fp := Fingerprint("sean_example")
	if len(fp) != KeyHashFingerprintLen {
		t.Fatalf("fingerprint length = %d, want %d", len(fp), KeyHashFingerprintLen)
	}
	if strings.ToLower(fp) != fp {
		t.Fatalf("fingerprint %q must be lowercase hex", fp)
	}
	if got, want := KeyHashLookupPattern("sean_example"), fp+":%"; got != want {
		t.Fatalf("KeyHashLookupPattern = %q, want %q", got, want)
	}
}

func TestHashAndVerifyAPIKey(t *testing.T) {
	params := testArgon2Params()
	key := mustGenerateAPIKey(t)
	stored, err := HashAPIKeyWithParams(key.Raw, params)
	if err != nil {
		t.Fatalf("HashAPIKeyWithParams: %v", err)
	}
	if !strings.HasPrefix(stored, Fingerprint(key.Raw)+":") {
		t.Fatalf("key hash %q does not start with <fingerprint>:", stored)
	}
	kh, err := ParseKeyHash(stored)
	if err != nil {
		t.Fatalf("ParseKeyHash: %v", err)
	}
	if kh.Fingerprint != Fingerprint(key.Raw) {
		t.Fatalf("fingerprint = %q, want %q", kh.Fingerprint, Fingerprint(key.Raw))
	}
	if kh.PHC.Params != params {
		t.Fatalf("parsed params = %+v, want %+v", kh.PHC.Params, params)
	}
	if kh.PHC.Algorithm != "argon2id" || kh.PHC.Version != 19 {
		t.Fatalf("unexpected PHC algorithm/version: %q %d", kh.PHC.Algorithm, kh.PHC.Version)
	}
	if kh.String() != stored {
		t.Fatalf("KeyHash.String() = %q, want %q", kh.String(), stored)
	}

	if ok, err := VerifyAPIKey(key.Raw, stored); err != nil || !ok {
		t.Fatalf("VerifyAPIKey(correct) = %v, %v; want true, nil", ok, err)
	}
	other := mustGenerateAPIKey(t)
	if ok, err := VerifyAPIKey(other.Raw, stored); err != nil || ok {
		t.Fatalf("VerifyAPIKey(other) = %v, %v; want false, nil", ok, err)
	}
	if ok, err := VerifyAPIKey(key.Raw+"x", stored); err != nil || ok {
		t.Fatalf("VerifyAPIKey(appended) = %v, %v; want false, nil", ok, err)
	}

	// A different, well-formed fingerprint must fail before argon2.
	wrongFP := Fingerprint(other.Raw) + stored[KeyHashFingerprintLen:]
	if ok, err := VerifyAPIKey(key.Raw, wrongFP); err != nil || ok {
		t.Fatalf("VerifyAPIKey(wrong fingerprint) = %v, %v; want false, nil", ok, err)
	}
	// A tampered PHC hash (still valid base64) must fail verification.
	tampered := stored[:len(stored)-2] + flipBase64(stored[len(stored)-2]) + stored[len(stored)-1:]
	if tampered == stored {
		t.Fatal("tampering helper did not change the stored hash")
	}
	if ok, err := VerifyAPIKey(key.Raw, tampered); err == nil && ok {
		t.Fatalf("VerifyAPIKey(tampered) = %v, %v; want false or error", ok, err)
	}
	// A tampered version makes the PHC malformed.
	badVersion := strings.Replace(stored, "$v=19$", "$v=18$", 1)
	if ok, err := VerifyAPIKey(key.Raw, badVersion); err == nil || ok {
		t.Fatalf("VerifyAPIKey(bad version) = %v, %v; want error", ok, err)
	}
}

func flipBase64(c byte) string {
	if string(c) == "A" {
		return "B"
	}
	return "A"
}

func TestHashAPIKeyDefaultParams(t *testing.T) {
	key := mustGenerateAPIKey(t)
	stored, err := HashAPIKey(key.Raw)
	if err != nil {
		t.Fatalf("HashAPIKey: %v", err)
	}
	if len(stored) > 128 {
		t.Fatalf("default key_hash length %d exceeds api_key.key_hash varchar(128)", len(stored))
	}
	if !strings.Contains(stored, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("default PHC parameters missing from %q", stored)
	}
	kh, err := ParseKeyHash(stored)
	if err != nil {
		t.Fatalf("ParseKeyHash(default): %v", err)
	}
	if kh.PHC.Params != DefaultArgon2Params() {
		t.Fatalf("default params parsed as %+v, want %+v", kh.PHC.Params, DefaultArgon2Params())
	}
	if ok, err := VerifyAPIKey(key.Raw, stored); err != nil || !ok {
		t.Fatalf("VerifyAPIKey(default) = %v, %v; want true, nil", ok, err)
	}
}

func TestHashAPIKeyWithRandIsDeterministic(t *testing.T) {
	key := "sean_deterministic_test"
	params := testArgon2Params()
	zeroSalt := make([]byte, params.SaltLength)
	first, err := HashAPIKeyWithRand(key, params, bytes.NewReader(zeroSalt))
	if err != nil {
		t.Fatalf("HashAPIKeyWithRand: %v", err)
	}
	second, err := HashAPIKeyWithRand(key, params, bytes.NewReader(zeroSalt))
	if err != nil {
		t.Fatalf("HashAPIKeyWithRand: %v", err)
	}
	if first != second {
		t.Fatal("identical salt must yield identical PHC strings")
	}
	kh, err := ParseKeyHash(first)
	if err != nil {
		t.Fatalf("ParseKeyHash: %v", err)
	}
	if !bytes.Equal(kh.PHC.Salt, zeroSalt) {
		t.Fatalf("salt = %x, want %x", kh.PHC.Salt, zeroSalt)
	}
	if ok, err := VerifyAPIKey(key, first); err != nil || !ok {
		t.Fatalf("VerifyAPIKey = %v, %v; want true, nil", ok, err)
	}
}

func TestParseKeyHashTable(t *testing.T) {
	key := mustGenerateAPIKey(t)
	params := testArgon2Params()
	stored, err := HashAPIKeyWithRand(key.Raw, params, bytes.NewReader(make([]byte, params.SaltLength)))
	if err != nil {
		t.Fatalf("HashAPIKeyWithRand: %v", err)
	}
	fp, phc, _ := strings.Cut(stored, ":")

	good := []struct {
		name   string
		stored string
		wantFP string
	}{
		{"valid", stored, fp},
		{"uppercase fingerprint accepted", strings.ToUpper(fp) + ":" + phc, fp},
	}
	for _, tc := range good {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseKeyHash(tc.stored)
			if err != nil {
				t.Fatalf("ParseKeyHash: %v", err)
			}
			if got.Fingerprint != tc.wantFP {
				t.Fatalf("fingerprint = %q, want %q", got.Fingerprint, tc.wantFP)
			}
			if got.PHC.String() != phc {
				t.Fatalf("phc = %q, want %q", got.PHC.String(), phc)
			}
		})
	}

	bad := []struct {
		name   string
		stored string
	}{
		{"empty", ""},
		{"no separator", fp},
		{"empty phc", fp + ":"},
		{"short fingerprint", fp[:15] + ":" + phc},
		{"long fingerprint", fp + "0:" + phc},
		{"non-hex fingerprint", "zzzzzzzzzzzzzzzz:" + phc},
		{"colon prefixed", ":" + fp + ":" + phc},
		{"bad phc", fp + ":not-a-phc"},
		{"bad algorithm", fp + ":" + strings.Replace(phc, "argon2id", "argon2i", 1)},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseKeyHash(tc.stored); err == nil {
				t.Fatalf("ParseKeyHash(%q) succeeded, want error", tc.stored)
			} else if !errors.Is(err, ErrInvalidKeyHash) {
				t.Fatalf("error %v does not wrap ErrInvalidKeyHash", err)
			}
		})
	}
	// A malformed PHC must also surface ErrInvalidPHC.
	_, err = ParseKeyHash(fp + ":" + strings.Replace(phc, "argon2id", "argon2i", 1))
	if !errors.Is(err, ErrInvalidKeyHash) || !errors.Is(err, ErrInvalidPHC) {
		t.Fatalf("error %v must wrap both ErrInvalidKeyHash and ErrInvalidPHC", err)
	}
}
