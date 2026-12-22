package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAllowedUploadExtension(t *testing.T) {
	ok := []string{"a.txt", "b.MD", "c.markdown", "d.csv", "e.json", "f.html", "g.htm", "h.docx", "i.xlsx", "j.pdf"}
	for _, n := range ok {
		if !allowedUploadExtension(n) {
			t.Fatalf("%s should be allowed", n)
		}
	}
	bad := []string{"a.exe", "b.zip", "c.png", "d.unknown", "e"}
	for _, n := range bad {
		if allowedUploadExtension(n) {
			t.Fatalf("%s should be rejected", n)
		}
	}
}

func TestRateLimitMiddleware(t *testing.T) {
	var calls int
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNoContent)
	})
	h := rateLimit(2, time.Minute, next)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("call %d status = %d, want 204", i, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third call status = %d, want 429", rec.Code)
	}
	if calls != 2 {
		t.Fatalf("handler calls = %d, want 2", calls)
	}
}
