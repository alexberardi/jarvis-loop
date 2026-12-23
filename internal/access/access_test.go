package access_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/access"
	"github.com/alexberardi/jarvis-loop/internal/access/accesstest"
	"github.com/alexberardi/jarvis-loop/internal/clock"
)

var t0 = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

var people = access.People{"alex@example.com": access.RoleUser, "sam@example.com": access.RoleCollaborator}

func TestVerify(t *testing.T) {
	f := accesstest.New(t)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	with := func(k string, v any) map[string]any {
		c := accesstest.Claims("Alex@Example.com", t0)
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
		return c
	}
	hdr := func(alg string) map[string]any { return map[string]any{"alg": alg, "kid": accesstest.Kid} }
	noneTok := func() string {
		b := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
		return b(`{"alg":"none","kid":"k1"}`) + "." + b(`{"email":"alex@example.com"}`) + "."
	}
	for _, tc := range []struct {
		name, tok, err string
	}{
		{"good", f.Sign(accesstest.Claims("Alex@Example.com", t0)), ""},
		{"aud as a string", f.Sign(with("aud", accesstest.AUD)), ""},
		{"wrong aud", f.Sign(with("aud", []string{"other"})), "another audience"},
		{"wrong iss", f.Sign(with("iss", "https://evil.cloudflareaccess.com")), "another issuer"},
		{"expired", f.Sign(with("exp", t0.Add(-time.Minute).Unix())), "expired"},
		{"expired within leeway", f.Sign(with("exp", t0.Add(-10*time.Second).Unix())), ""},
		{"no exp", f.Sign(with("exp", nil)), "expired"},
		{"nbf in the future", f.Sign(with("nbf", t0.Add(5*time.Minute).Unix())), "not valid yet"},
		{"missing email", f.Sign(with("email", nil)), "no email"},
		{"bad signature", f.SignWith(other, hdr("RS256"), accesstest.Claims("alex@example.com", t0)), "bad token signature"},
		{"HS256 refused", f.SignWith(f.Key, hdr("HS256"), accesstest.Claims("alex@example.com", t0)), "only RS256"},
		{"alg none refused", noneTok(), "only RS256"},
		{"malformed", "abc.def", "malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := f.Verifier(t, people, clock.NewFake(t0))
			email, err := v.Verify(t.Context(), tc.tok)
			if tc.err == "" {
				if err != nil || email != "alex@example.com" {
					t.Fatalf("got %q, %v", email, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("err %v, want %q", err, tc.err)
			}
			if strings.Contains(err.Error(), "alex") {
				t.Errorf("error names the email: %v", err)
			}
		})
	}
}

func TestUnknownKidRefetchesAtMostOncePerMinute(t *testing.T) {
	f := accesstest.New(t)
	clk := clock.NewFake(t0)
	v := f.Verifier(t, people, clk)
	if _, err := v.Verify(t.Context(), f.Sign(accesstest.Claims("alex@example.com", t0))); err != nil {
		t.Fatal(err)
	}
	if n := f.Fetches.Load(); n != 1 {
		t.Fatalf("fetches %d", n)
	}
	// Cloudflare rotates: a new key id the cache does not know yet.
	newKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	f.Key, f.Kid = newKey, "k2"
	rotated := func() string { return f.Sign(accesstest.Claims("alex@example.com", clk.Now())) }
	if _, err := v.Verify(t.Context(), rotated()); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Fatalf("within the minute: %v", err)
	}
	if n := f.Fetches.Load(); n != 1 {
		t.Fatalf("refetched within the minute: %d", n)
	}
	clk.Advance(time.Minute)
	if _, err := v.Verify(t.Context(), rotated()); err != nil {
		t.Fatalf("after a minute: %v", err)
	}
	if n := f.Fetches.Load(); n != 2 {
		t.Fatalf("fetches %d", n)
	}
	// Known keys need no fetch.
	if _, err := v.Verify(t.Context(), rotated()); err != nil || f.Fetches.Load() != 2 {
		t.Fatalf("%v, fetches %d", err, f.Fetches.Load())
	}
}

// A client hanging up on the request that fetches the keys does not cancel the fetch: the keys
// still arrive, and the cache is not left marked fetched with nothing in it.
func TestCancelledRequestStillFetches(t *testing.T) {
	f := accesstest.New(t)
	v := f.Verifier(t, people, clock.NewFake(t0))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := v.Verify(ctx, f.Sign(accesstest.Claims("alex@example.com", t0))); err != nil {
		t.Fatalf("cancelled request: %v", err)
	}
	if _, err := v.Verify(t.Context(), f.Sign(accesstest.Claims("alex@example.com", t0))); err != nil || f.Fetches.Load() != 1 {
		t.Fatalf("next request: %v, fetches %d", err, f.Fetches.Load())
	}
}

func TestIdentify(t *testing.T) {
	f := accesstest.New(t)
	v := f.Verifier(t, people, clock.NewFake(t0))
	req := func(header, cookie string) *http.Request {
		r, _ := http.NewRequest("GET", "/", nil)
		if header != "" {
			r.Header.Set(access.Header, header)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: access.Cookie, Value: cookie})
		}
		return r
	}
	if _, err := v.Identify(req("", "")); err != access.ErrNoToken {
		t.Fatalf("no token: %v", err)
	}
	p, err := v.Identify(req(f.Sign(accesstest.Claims("SAM@example.com", t0)), ""))
	if err != nil || p.Email != "sam@example.com" || p.Role != access.RoleCollaborator {
		t.Fatalf("header: %+v %v", p, err)
	}
	p, err = v.Identify(req("", f.Sign(accesstest.Claims("alex@example.com", t0))))
	if err != nil || p.Role != access.RoleUser {
		t.Fatalf("cookie: %+v %v", p, err)
	}
	if _, err := v.Identify(req(f.Sign(accesstest.Claims("stranger@example.com", t0)), "")); err == nil || strings.Contains(err.Error(), "stranger") {
		t.Fatalf("not listed: %v", err)
	}
}

func TestParsePeople(t *testing.T) {
	p, err := access.ParsePeople(strings.NewReader("# who\n\nAlex@Example.com\tuser\nsam@example.com\tcollaborator\n"))
	if err != nil || p["alex@example.com"] != access.RoleUser || p["sam@example.com"] != access.RoleCollaborator || len(p) != 2 {
		t.Fatalf("%v %v", p, err)
	}
	for _, bad := range []string{
		"", "# only a comment\n", "alex@example.com\n", "alex@example.com\tadmin\n", "alex\tuser\n",
		"alex@example.com\tuser\nALEX@example.com\tcollaborator\n", "a@b.c\tuser\textra\n",
	} {
		if _, err := access.ParsePeople(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		} else if strings.Contains(err.Error(), "example.com") {
			t.Errorf("error names the email: %v", err)
		}
	}
}

func TestLoadPeopleRefusesOpenModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "people")
	os.WriteFile(path, []byte("alex@example.com\tuser\n"), 0o644)
	if _, err := access.LoadPeople(path); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("0644: %v", err)
	}
	os.Chmod(path, 0o600)
	if p, err := access.LoadPeople(path); err != nil || p["alex@example.com"] != access.RoleUser {
		t.Fatalf("0600: %v %v", p, err)
	}
}

func TestNewChecksConfig(t *testing.T) {
	clk := clock.NewFake(t0)
	for _, c := range []access.Config{
		{Team: "", AUD: "a", People: people, Clock: clk},
		{Team: "team.evil.com/x", AUD: "a", People: people, Clock: clk},
		{Team: "team", AUD: " ", People: people, Clock: clk},
		{Team: "team", AUD: "a", Clock: clk},
	} {
		if _, err := access.New(c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}
