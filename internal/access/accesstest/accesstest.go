// Package accesstest is a fake Cloudflare Access team for tests: an RSA key, its JWKS served by
// httptest, and tokens signed with it.
package accesstest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/access"
	"github.com/alexberardi/jarvis-loop/internal/clock"
)

// Team and AUD are the fake team's.
const (
	Team = "testteam"
	AUD  = "test-aud-tag"
	Iss  = "https://" + Team + ".cloudflareaccess.com"
	Kid  = "k1"
)

// Fake is the team: its key, its key server and how often that was asked.
type Fake struct {
	Key     *rsa.PrivateKey
	Kid     string
	Srv     *httptest.Server
	Fetches atomic.Int32
}

// New starts the key server (closed with the test).
func New(t testing.TB) *Fake {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &Fake{Key: key, Kid: Kid}
	f.Srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.Fetches.Add(1)
		pub := f.Key.PublicKey
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": f.Kid, "kty": "RSA", "alg": "RS256",
			"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes()),
		}}})
	}))
	t.Cleanup(f.Srv.Close)
	return f
}

// Verifier is a verifier of this team's tokens.
func (f *Fake) Verifier(t testing.TB, people access.People, clk clock.Clock) *access.Verifier {
	t.Helper()
	v, err := access.New(access.Config{Team: Team, AUD: AUD, People: people, Clock: clk, CertsURL: f.Srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Claims are a good token's for email at now; change them before Sign.
func Claims(email string, now time.Time) map[string]any {
	return map[string]any{"aud": []string{AUD}, "iss": Iss, "email": email,
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(time.Hour).Unix()}
}

// Sign signs claims with the team's key (RS256, kid Kid).
func (f *Fake) Sign(claims map[string]any) string {
	return f.SignWith(f.Key, map[string]any{"alg": "RS256", "kid": f.Kid, "typ": "JWT"}, claims)
}

// SignWith signs with any key and header.
func (f *Fake) SignWith(key *rsa.PrivateKey, header, claims map[string]any) string {
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	in := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(in))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return in + "." + b64(sig)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
