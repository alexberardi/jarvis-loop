// Package access verifies Cloudflare Access sign-ins for loopd's browser routes
// (docs/decisions/2026-12-22-site-access-and-requests.md). Cloudflare puts a signed JWT on every
// request it lets through (the Cf-Access-Jwt-Assertion header, and the CF_Authorization cookie);
// loopd checks it against the team's keys, so a request that did not come through Access (the
// bare fly.dev address) carries no identity. Who may sign in, and as what, is loopd's people file.
//
// Errors are the reason, never the token or the email: they are logged.
package access

import (
	"bufio"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/clock"
)

// Roles a person signs in as.
const (
	// RoleUser is the loop's user: the same powers on the site as the user token.
	RoleUser = "user"
	// RoleCollaborator files requests and follows them (/requests, /progress) and nothing else.
	RoleCollaborator = "collaborator"
)

// Header and Cookie carry Cloudflare's signed assertion.
const (
	Header = "Cf-Access-Jwt-Assertion"
	Cookie = "CF_Authorization"
)

// Leeway is the clock skew allowed on exp and nbf.
const Leeway = 30 * time.Second

// RefetchEvery is how often an unknown key id may fetch the team's keys again.
const RefetchEvery = time.Minute

// FetchTimeout bounds one fetch of the team's keys.
const FetchTimeout = 10 * time.Second

// ErrNoToken is a request with no Access assertion at all.
var ErrNoToken = errors.New("no access token")

// Person is who signed in.
type Person struct {
	Email string
	Role  string
}

// People maps a lower-case email to its role.
type People map[string]string

// LoadPeople reads a people file and refuses one that group or others can read or write.
func LoadPeople(path string) (People, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is mode %04o; it lists people, so make it 0600", path, fi.Mode().Perm())
	}
	return ParsePeople(f)
}

// ParsePeople reads "email<TAB>role" lines; blank lines and lines starting with # are skipped.
// Error messages name the line, never the email.
func ParsePeople(r io.Reader) (People, error) {
	p := People{}
	sc := bufio.NewScanner(r)
	line := 0
	for sc.Scan() {
		line++
		s := strings.TrimSpace(sc.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		email, role, ok := strings.Cut(s, "\t")
		email, role = strings.ToLower(strings.TrimSpace(email)), strings.TrimSpace(role)
		if !ok || strings.Contains(role, "\t") {
			return nil, fmt.Errorf("people line %d: want email<TAB>role", line)
		}
		if at := strings.IndexByte(email, '@'); at <= 0 || at == len(email)-1 || strings.ContainsAny(email, " \t") {
			return nil, fmt.Errorf("people line %d: not an email address", line)
		}
		if role != RoleUser && role != RoleCollaborator {
			return nil, fmt.Errorf("people line %d: role must be user or collaborator", line)
		}
		if _, dup := p[email]; dup {
			return nil, fmt.Errorf("people line %d: listed twice", line)
		}
		p[email] = role
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(p) == 0 {
		return nil, errors.New("people file lists nobody")
	}
	return p, nil
}

// Config configures a Verifier.
type Config struct {
	// Team is the Zero Trust team name: <team>.cloudflareaccess.com.
	Team string
	// AUD is the Access application's audience tag.
	AUD    string
	People People
	Clock  clock.Clock
	// Client fetches the keys (default: http.DefaultClient; each fetch has FetchTimeout).
	Client *http.Client
	// CertsURL overrides the team's key URL (tests).
	CertsURL string
}

// Verifier checks Access assertions against the team's keys, kept in memory.
type Verifier struct {
	cfg    Config
	issuer string

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time // the last fetch, successful or not
}

var teamRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// New returns a Verifier; Team, AUD, People and Clock are required.
func New(cfg Config) (*Verifier, error) {
	if !teamRe.MatchString(cfg.Team) {
		return nil, fmt.Errorf("access team %q: want the team name (<team>.cloudflareaccess.com)", cfg.Team)
	}
	if strings.TrimSpace(cfg.AUD) == "" {
		return nil, errors.New("access aud is empty")
	}
	if len(cfg.People) == 0 || cfg.Clock == nil {
		return nil, errors.New("access needs people and a clock")
	}
	issuer := "https://" + cfg.Team + ".cloudflareaccess.com"
	if cfg.CertsURL == "" {
		cfg.CertsURL = issuer + "/cdn-cgi/access/certs"
	}
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	return &Verifier{cfg: cfg, issuer: issuer}, nil
}

// Identify returns who signed in on r: ErrNoToken when r carries no assertion, another error
// (the reason) when it carries a bad one or the person is not on the people list.
func (v *Verifier) Identify(r *http.Request) (Person, error) {
	tok := r.Header.Get(Header)
	if tok == "" {
		if c, err := r.Cookie(Cookie); err == nil {
			tok = c.Value
		}
	}
	if tok == "" {
		return Person{}, ErrNoToken
	}
	email, err := v.Verify(r.Context(), tok)
	if err != nil {
		return Person{}, err
	}
	role, ok := v.cfg.People[email]
	if !ok {
		return Person{}, errors.New("signed in, but not on the people list")
	}
	return Person{Email: email, Role: role}, nil
}

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type claims struct {
	Aud   json.RawMessage `json:"aud"`
	Iss   string          `json:"iss"`
	Exp   int64           `json:"exp"`
	Nbf   int64           `json:"nbf"`
	Email string          `json:"email"`
}

// Verify checks a token's signature (RS256 only), audience, issuer and times, and returns its
// email, lower-cased.
func (v *Verifier) Verify(ctx context.Context, tok string) (string, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed token")
	}
	var h header
	if err := decodePart(parts[0], &h); err != nil {
		return "", errors.New("malformed token header")
	}
	if h.Alg != "RS256" {
		return "", fmt.Errorf("token alg %q refused: only RS256", h.Alg)
	}
	key, err := v.key(ctx, h.Kid)
	if err != nil {
		return "", err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", errors.New("malformed token signature")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return "", errors.New("bad token signature")
	}
	var c claims
	if err := decodePart(parts[1], &c); err != nil {
		return "", errors.New("malformed token claims")
	}
	if !hasAud(c.Aud, v.cfg.AUD) {
		return "", errors.New("token is for another audience")
	}
	if c.Iss != v.issuer {
		return "", errors.New("token is from another issuer")
	}
	now := v.cfg.Clock.Now()
	if c.Exp == 0 || now.After(time.Unix(c.Exp, 0).Add(Leeway)) {
		return "", errors.New("token expired")
	}
	if c.Nbf != 0 && now.Add(Leeway).Before(time.Unix(c.Nbf, 0)) {
		return "", errors.New("token not valid yet")
	}
	if c.Email == "" {
		return "", errors.New("token has no email")
	}
	return strings.ToLower(c.Email), nil
}

func decodePart(s string, v any) error {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// hasAud reads aud as a string or a list of strings.
func hasAud(raw json.RawMessage, want string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == want
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		for _, a := range many {
			if a == want {
				return true
			}
		}
	}
	return false
}

// key returns the team's key with this id, fetching the keys when it is unknown (Cloudflare
// rotates them), at most once per RefetchEvery.
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	if k, ok := v.keys[kid]; ok {
		v.mu.Unlock()
		return k, nil
	}
	now := v.cfg.Clock.Now()
	if !v.fetched.IsZero() && now.Sub(v.fetched) < RefetchEvery {
		v.mu.Unlock()
		return nil, errors.New("token signed with an unknown key")
	}
	v.fetched = now
	v.mu.Unlock()
	// Not under the lock, and not on the request's context: a client that hangs up must not
	// leave the fetch marked done but never finished, blocking the next one for a minute.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), FetchTimeout)
	defer cancel()
	keys, err := v.fetch(fctx)
	if err != nil {
		return nil, fmt.Errorf("fetching the team's keys: %w", err)
	}
	v.mu.Lock()
	v.keys = keys
	v.mu.Unlock()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("token signed with an unknown key")
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.cfg.CertsURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	return keys, nil
}
