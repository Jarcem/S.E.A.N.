package service

import (
	"context"
	"net/url"
	"testing"
)

func TestValidatePublicSourceURL(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"public https", "https://8.8.8.8/doc.txt", false},
		{"public http", "http://1.1.1.1/doc.txt", false},
		{"loopback", "http://127.0.0.1/meta", true},
		{"private", "http://10.0.0.8/meta", true},
		{"link-local metadata", "http://169.254.169.254/latest/meta-data", true},
		{"non-standard port", "http://8.8.8.8:8080/x", true},
		{"userinfo", "http://user:pass@8.8.8.8/x", true},
		{"ftp scheme", "ftp://8.8.8.8/x", true},
		{"empty host", "http:///x", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			err = validatePublicSourceURL(ctx, u)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s", tc.raw)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.raw, err)
			}
		})
	}
}
