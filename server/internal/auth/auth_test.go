package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPasswordAndTokenHashing(t *testing.T) {
	hash, err := HashPassword("s3cr3t-pass")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !VerifyPassword(hash, "s3cr3t-pass") {
		t.Fatal("VerifyPassword expected true for matching password")
	}
	if VerifyPassword(hash, "wrong") {
		t.Fatal("VerifyPassword expected false for wrong password")
	}

	tok, err := GenerateToken("dev_", 16)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	if len(tok) != 4+32 {
		t.Fatalf("unexpected token length: %d", len(tok))
	}
	h1 := HashToken(tok)
	h2 := HashToken(tok)
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("HashToken invalid: %s", h1)
	}
}

func TestExtractBearer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ws/device?token=leak", nil)
	if got := ExtractBearer(req); got != "" {
		t.Fatalf("expected empty bearer when only query token exists, got %q", got)
	}
	req.Header.Set("Authorization", "bearer  dev_abc123 ")
	if got := ExtractBearer(req); got != "dev_abc123" {
		t.Fatalf("expected dev_abc123, got %q", got)
	}
}

func TestLoginRateLimiter(t *testing.T) {
	now := time.Unix(1700000000, 0)
	lim := NewLoginRateLimiter(10, time.Minute)
	lim.nowFunc = func() time.Time { return now }

	ip := "203.0.113.10"
	for i := 0; i < 10; i++ {
		if !lim.Allow(ip) {
			t.Fatalf("expected Allow=true at attempt %d", i)
		}
		lim.RecordFailure(ip)
	}
	if lim.Allow(ip) {
		t.Fatal("expected Allow=false after 10 failures")
	}

	// Different IP stays unaffected.
	if !lim.Allow("203.0.113.11") {
		t.Fatal("expected other IP to be allowed")
	}

	// Advancing past the 1m window restores access.
	now = now.Add(61 * time.Second)
	if !lim.Allow(ip) {
		t.Fatal("expected Allow=true after window expiry")
	}

	// Reset clears failures.
	lim.RecordFailure(ip)
	lim.Reset(ip)
	if len(lim.failures[ip]) != 0 {
		t.Fatal("expected Reset to clear failures")
	}

	// Expired IPs are swept once map grows beyond 1000 keys.
	for i := 0; i < 1005; i++ {
		lim.RecordFailure("198.51.100." + string(rune('a'+(i%26))) + time.Duration(i).String())
	}
	now = now.Add(2 * time.Minute)
	lim.RecordFailure("203.0.113.99")
	if len(lim.failures) != 1 {
		t.Fatalf("expected expired IPs swept to 1 remaining key, got %d", len(lim.failures))
	}
}
