package auth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestDefaultArgon2Params(t *testing.T) {
	p := DefaultArgon2Params()
	if p.Memory != 65536 || p.Iterations != 3 || p.Parallelism != 2 || p.SaltLength != 16 || p.KeyLength != 32 {
		t.Fatalf("DefaultArgon2Params() = %+v, want m=65536,t=3,p=2,salt=16,key=32", p)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("default params must validate: %v", err)
	}
}

func TestArgon2ParamsValidate(t *testing.T) {
	base := testArgon2Params()
	cases := []struct {
		name    string
		mutate  func(*Argon2Params)
		wantErr bool
	}{
		{"default", func(p *Argon2Params) { *p = DefaultArgon2Params() }, false},
		{"small valid", func(p *Argon2Params) {}, false},
		{"zero memory", func(p *Argon2Params) { p.Memory = 0 }, true},
		{"zero iterations", func(p *Argon2Params) { p.Iterations = 0 }, true},
		{"zero parallelism", func(p *Argon2Params) { p.Parallelism = 0 }, true},
		{"memory below 8*p", func(p *Argon2Params) { p.Memory = 7 }, true},
		{"memory at 8*p", func(p *Argon2Params) { p.Memory = 8 }, false},
		{"memory above cap", func(p *Argon2Params) { p.Memory = maxArgon2Memory + 1 }, true},
		{"iterations above cap", func(p *Argon2Params) { p.Iterations = maxArgon2Iterations + 1 }, true},
		{"parallelism above cap", func(p *Argon2Params) { p.Parallelism = maxArgon2Parallelism + 1 }, true},
		{"salt too short", func(p *Argon2Params) { p.SaltLength = minArgon2SaltLength - 1 }, true},
		{"salt too long", func(p *Argon2Params) { p.SaltLength = maxArgon2SaltLength + 1 }, true},
		{"key too short", func(p *Argon2Params) { p.KeyLength = minArgon2KeyLength - 1 }, true},
		{"key too long", func(p *Argon2Params) { p.KeyLength = maxArgon2KeyLength + 1 }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.mutate(&p)
			err := p.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("Validate(%+v) = nil, want error", p)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate(%+v) = %v, want nil", p, err)
			}
		})
	}
}

func TestHashArgon2idAndVerify(t *testing.T) {
	params := testArgon2Params()
	secret := []byte("correct horse battery staple")
	phc, err := HashArgon2id(secret, params)
	if err != nil {
		t.Fatalf("HashArgon2id: %v", err)
	}
	if !strings.HasPrefix(phc, "$argon2id$v=19$m=1024,t=1,p=1$") {
		t.Fatalf("PHC string %q does not use the expected parameters", phc)
	}
	parsed, err := ParsePHC(phc)
	if err != nil {
		t.Fatalf("ParsePHC: %v", err)
	}
	if parsed.Algorithm != "argon2id" || parsed.Version != 19 {
		t.Fatalf("algorithm/version = %q/%d", parsed.Algorithm, parsed.Version)
	}
	if parsed.Params != params {
		t.Fatalf("parsed params = %+v, want %+v", parsed.Params, params)
	}
	if len(parsed.Salt) != int(params.SaltLength) || len(parsed.Hash) != int(params.KeyLength) {
		t.Fatalf("salt/hash lengths = %d/%d", len(parsed.Salt), len(parsed.Hash))
	}
	if parsed.String() != phc {
		t.Fatalf("PHC round trip = %q, want %q", parsed.String(), phc)
	}
	if ok, err := VerifyArgon2id(secret, phc); err != nil || !ok {
		t.Fatalf("VerifyArgon2id(correct) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := VerifyArgon2id([]byte("wrong secret"), phc); err != nil || ok {
		t.Fatalf("VerifyArgon2id(wrong) = %v, %v; want false, nil", ok, err)
	}
	if ok, err := VerifyArgon2id(nil, phc); err != nil || ok {
		t.Fatalf("VerifyArgon2id(empty) = %v, %v; want false, nil", ok, err)
	}
	second, err := HashArgon2id(secret, params)
	if err != nil {
		t.Fatalf("HashArgon2id(second): %v", err)
	}
	if second == phc {
		t.Fatal("two hashes of the same secret must use different salts")
	}
	if ok, err := VerifyArgon2id(secret, second); err != nil || !ok {
		t.Fatalf("VerifyArgon2id(second) = %v, %v", ok, err)
	}
}

func TestHashArgon2idDefaultParams(t *testing.T) {
	secret := []byte("default params")
	phc, err := HashArgon2id(secret, DefaultArgon2Params())
	if err != nil {
		t.Fatalf("HashArgon2id(default): %v", err)
	}
	if !strings.HasPrefix(phc, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("PHC string %q does not use default params", phc)
	}
	parsed, err := ParsePHC(phc)
	if err != nil {
		t.Fatalf("ParsePHC(default): %v", err)
	}
	if parsed.Params != DefaultArgon2Params() {
		t.Fatalf("parsed params = %+v, want %+v", parsed.Params, DefaultArgon2Params())
	}
	if ok, err := VerifyArgon2id(secret, phc); err != nil || !ok {
		t.Fatalf("VerifyArgon2id(default) = %v, %v; want true, nil", ok, err)
	}
	// The encoded PHC must stay well under api_key.key_hash varchar(128).
	if len(Fingerprint("x")+":"+phc) > 128 {
		t.Fatalf("fingerprint + default PHC is too long for varchar(128): %d", len(Fingerprint("x")+":"+phc))
	}
}

func TestHashArgon2idInvalidParams(t *testing.T) {
	cases := []struct {
		name   string
		params Argon2Params
	}{
		{"zero memory", Argon2Params{Memory: 0, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}},
		{"salt too short", Argon2Params{Memory: 1024, Iterations: 1, Parallelism: 1, SaltLength: 4, KeyLength: 32}},
		{"key too short", Argon2Params{Memory: 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 4}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := HashArgon2id([]byte("secret"), tc.params); err == nil {
				t.Fatal("HashArgon2id with invalid params must fail")
			}
		})
	}
}

func TestHashArgon2idWithRand(t *testing.T) {
	params := testArgon2Params()
	zeroSalt := make([]byte, params.SaltLength)
	phc, err := HashArgon2idWithRand([]byte("secret"), params, bytes.NewReader(zeroSalt))
	if err != nil {
		t.Fatalf("HashArgon2idWithRand: %v", err)
	}
	parsed, err := ParsePHC(phc)
	if err != nil {
		t.Fatalf("ParsePHC: %v", err)
	}
	if !bytes.Equal(parsed.Salt, zeroSalt) {
		t.Fatalf("salt = %x, want %x", parsed.Salt, zeroSalt)
	}
	if want := base64.RawStdEncoding.EncodeToString(zeroSalt); !strings.Contains(phc, "$"+want+"$") {
		t.Fatalf("PHC %q does not contain the expected unpadded salt %q", phc, want)
	}
	if ok, err := VerifyArgon2id([]byte("secret"), phc); err != nil || !ok {
		t.Fatalf("VerifyArgon2id = %v, %v", ok, err)
	}
	if _, err := HashArgon2idWithRand([]byte("secret"), params, bytes.NewReader(zeroSalt[:4])); err == nil {
		t.Fatal("short randomness source must fail")
	}
}

func TestParsePHCInvalid(t *testing.T) {
	params := testArgon2Params()
	valid, err := HashArgon2idWithRand([]byte("secret"), params, bytes.NewReader(make([]byte, params.SaltLength)))
	if err != nil {
		t.Fatalf("HashArgon2idWithRand: %v", err)
	}
	parts := strings.Split(valid, "$") // ["", "argon2id", "v=19", "m=...,t=...,p=...", salt, hash]
	salt := parts[4]
	paddedSalt := base64.StdEncoding.EncodeToString(make([]byte, params.SaltLength))

	cases := []struct {
		name    string
		encoded string
	}{
		{"empty", ""},
		{"no leading dollar", strings.TrimPrefix(valid, "$")},
		{"wrong algorithm", strings.Replace(valid, "$argon2id$", "$argon2i$", 1)},
		{"wrong version", strings.Replace(valid, "$v=19$", "$v=18$", 1)},
		{"non numeric version", strings.Replace(valid, "$v=19$", "$v=x$", 1)},
		{"missing version", strings.Replace(valid, "$v=19$", "$", 1)},
		{"unknown parameter", strings.Replace(valid, "t=1", "t=1,x=2", 1)},
		{"duplicate parameter", strings.Replace(valid, "m=1024", "m=1024,m=1024", 1)},
		{"malformed parameter", strings.Replace(valid, "m=1024", "m1024", 1)},
		{"missing parameter", strings.Replace(valid, "m=1024,", "", 1)},
		{"zero memory", strings.Replace(valid, "m=1024", "m=0", 1)},
		{"zero iterations", strings.Replace(valid, "t=1", "t=0", 1)},
		{"zero parallelism", strings.Replace(valid, "p=1", "p=0", 1)},
		{"memory below 8*p", strings.Replace(valid, "m=1024,t=1,p=1", "m=7,t=1,p=1", 1)},
		{"memory above cap", strings.Replace(valid, "m=1024,t=1,p=1", "m=99999999,t=1,p=1", 1)},
		{"iterations above cap", strings.Replace(valid, "t=1", "t=99", 1)},
		{"invalid salt base64", strings.Replace(valid, "$"+salt+"$", "$!!!!$", 1)},
		{"padded salt", strings.Replace(valid, "$"+salt+"$", "$"+paddedSalt+"$", 1)},
		{"short salt", strings.Replace(valid, "$"+salt+"$", "$AAAA$", 1)},
		{"short hash", strings.Replace(valid, "$"+parts[5], "$AAAA", 1)},
		{"invalid hash base64", strings.Replace(valid, "$"+parts[5], "$!!!!", 1)},
		{"extra segment", valid + "$extra"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParsePHC(tc.encoded); err == nil {
				t.Fatalf("ParsePHC(%q) succeeded, want error", tc.encoded)
			} else if !errors.Is(err, ErrInvalidPHC) {
				t.Fatalf("error %v does not wrap ErrInvalidPHC", err)
			}
			if ok, err := VerifyArgon2id([]byte("secret"), tc.encoded); err == nil || ok {
				t.Fatalf("VerifyArgon2id(%q) = %v, %v; want error", tc.encoded, ok, err)
			}
		})
	}
}
