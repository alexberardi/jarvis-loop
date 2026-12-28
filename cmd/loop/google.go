package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// loop google-consent: the one-time consent for the setup journey's throwaway Google account
// (#248, docs/decisions/2026-12-28-google-journey-consent.md). The user signs in by hand in their
// own browser; this keeps only the refresh token (with the OAuth client it belongs to) in a 0600
// env file. No password is asked for or stored, and the token is never printed.

const googleConsentUsage = `usage: loop google-consent --client FILE [--account EMAIL] [--out FILE] [--scope S ...]

  FILE: the OAuth client JSON (type "Desktop app") downloaded from the Google Cloud console
  EMAIL: the test account to consent as (default ` + defaultJourneyAccount + `); a token for
         any other account is refused
  --out: the env file to write (default ~/.config/jarvis-loop/google-journey.env, mode 0600)
  --scope: replaces the default scopes (calendar.events, gmail.readonly, gmail.insert)

Open the printed URL in a browser, sign in as EMAIL and allow. The browser then lands on
127.0.0.1: if that is this machine it finishes by itself, otherwise paste the address it
landed on (or just the code) here.
`

const defaultJourneyAccount = "jarvisautomationtest@gmail.com"

var defaultJourneyScopes = []string{
	"https://www.googleapis.com/auth/calendar.events", // seed and read the known events
	"https://www.googleapis.com/auth/gmail.readonly",  // read mail, and the profile check below
	"https://www.googleapis.com/auth/gmail.insert",    // seed the known message
}

// Google's endpoints; tests point them at a fake.
var (
	googleAuthURL    = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL   = "https://oauth2.googleapis.com/token"
	googleProfileURL = "https://gmail.googleapis.com/gmail/v1/users/me/profile"
)

type googleClient struct{ ID, Secret string }

// readGoogleClient reads the console's client JSON ({"installed": {...}}, or "web").
func readGoogleClient(path string) (googleClient, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return googleClient{}, err
	}
	var f map[string]struct {
		ID     string `json:"client_id"`
		Secret string `json:"client_secret"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return googleClient{}, fmt.Errorf("%s: %v", path, err)
	}
	for _, k := range []string{"installed", "web"} {
		if c, ok := f[k]; ok && c.ID != "" && c.Secret != "" {
			return googleClient{c.ID, c.Secret}, nil
		}
	}
	return googleClient{}, fmt.Errorf("%s: no installed.client_id and client_secret (download the Desktop app client's JSON)", path)
}

func randToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// consentURL asks for offline access with a fresh consent (so Google returns a refresh token),
// pinned to the account by login_hint, with PKCE and a state.
func consentURL(c googleClient, redirect, account, state, verifier string, scopes []string) string {
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id": {c.ID}, "redirect_uri": {redirect}, "response_type": {"code"},
		"scope": {strings.Join(scopes, " ")}, "access_type": {"offline"}, "prompt": {"consent"},
		"login_hint": {account}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	return googleAuthURL + "?" + q.Encode()
}

// codeFrom takes the code out of a redirect's query (or a pasted address, or a bare code),
// refusing a state that is not ours or an error Google sent back.
func codeFrom(s, state string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("nothing pasted")
	}
	if !strings.Contains(s, "code=") && !strings.Contains(s, "error=") {
		return s, nil // a bare code
	}
	if i := strings.IndexByte(s, '?'); i >= 0 {
		s = s[i+1:]
	}
	q, err := url.ParseQuery(s)
	if err != nil {
		return "", err
	}
	if e := q.Get("error"); e != "" {
		return "", fmt.Errorf("google refused the consent: %s", e)
	}
	if q.Get("state") != state {
		return "", fmt.Errorf("the redirect's state is not this run's: start again")
	}
	if q.Get("code") == "" {
		return "", fmt.Errorf("no code in the redirect")
	}
	return q.Get("code"), nil
}

// exchange trades the code for tokens and checks they belong to account. It returns only the
// refresh token.
func exchange(hc *http.Client, c googleClient, code, verifier, redirect, account string) (string, error) {
	resp, err := hc.PostForm(googleTokenURL, url.Values{
		"client_id": {c.ID}, "client_secret": {c.Secret}, "code": {code}, "code_verifier": {verifier},
		"redirect_uri": {redirect}, "grant_type": {"authorization_code"},
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var tok struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Error   string `json:"error"`
		Desc    string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tok); err != nil {
		return "", fmt.Errorf("token exchange: HTTP %d: %v", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || tok.Error != "" {
		return "", fmt.Errorf("token exchange: HTTP %d: %s %s", resp.StatusCode, tok.Error, tok.Desc)
	}
	if tok.Refresh == "" {
		return "", fmt.Errorf("google returned no refresh token: remove the app's access at myaccount.google.com/permissions and run this again")
	}
	req, _ := http.NewRequest(http.MethodGet, googleProfileURL, nil)
	req.Header.Set("Authorization", "Bearer "+tok.Access)
	pr, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer pr.Body.Close()
	var prof struct {
		Email string `json:"emailAddress"`
	}
	if err := json.NewDecoder(io.LimitReader(pr.Body, 1<<20)).Decode(&prof); err != nil || pr.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checking the account (gmail profile): HTTP %d", pr.StatusCode)
	}
	if !strings.EqualFold(prof.Email, account) {
		// Never keep a token for another account (the user's own, signed in by mistake).
		return "", fmt.Errorf("signed in as %s, not %s: nothing stored; sign in as %s and run this again", prof.Email, account, account)
	}
	return tok.Refresh, nil
}

// writeJourneyEnv writes the env file the journey lane sources, 0600 in a 0700 dir, atomically.
func writeJourneyEnv(path string, c googleClient, account, refresh string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	body := fmt.Sprintf("# loop google-consent, %s: the setup journey's test Google account (#248). Secret.\n"+
		"GOOGLE_JOURNEY_ACCOUNT=%s\nGOOGLE_CLIENT_ID=%s\nGOOGLE_CLIENT_SECRET=%s\nGOOGLE_REFRESH_TOKEN=%s\n",
		time.Now().UTC().Format(time.DateOnly), account, c.ID, c.Secret, refresh)
	tmp, err := os.CreateTemp(filepath.Dir(path), ".google-journey-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path) // CreateTemp made it 0600
}

func googleConsent(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	pos, flags, err := parseArgs(args, []string{"client", "account", "out", "scope"})
	if err == nil && (len(pos) > 0 || last(flags, "client") == "") {
		err = usageError("google-consent takes --client FILE and no other arguments")
	}
	if err != nil {
		fmt.Fprintf(stderr, "loop: %v\n\n%s", err, googleConsentUsage)
		return 2
	}
	if err := doGoogleConsent(flags, stdin, stdout); err != nil {
		fmt.Fprintf(stderr, "loop: google-consent: %v\n", err)
		return 1
	}
	return 0
}

func doGoogleConsent(flags map[string][]string, stdin io.Reader, stdout io.Writer) error {
	c, err := readGoogleClient(last(flags, "client"))
	if err != nil {
		return err
	}
	account := last(flags, "account")
	if account == "" {
		account = defaultJourneyAccount
	}
	out := last(flags, "out")
	if out == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		out = filepath.Join(h, ".config", "jarvis-loop", "google-journey.env")
	}
	scopes := flags["scope"]
	if len(scopes) == 0 {
		scopes = defaultJourneyScopes
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	redirect := "http://" + ln.Addr().String() + "/"
	state, verifier := randToken(), randToken()
	got := make(chan string, 2)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") == "" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintln(w, "Done: go back to the terminal.")
		select { // a retried redirect must not block the handler (and with it the shutdown)
		case got <- r.URL.RawQuery:
		default:
		}
	})}
	go srv.Serve(ln)
	defer srv.Shutdown(context.Background())
	go func() {
		line, _ := bufio.NewReader(stdin).ReadString('\n')
		got <- line
	}()

	fmt.Fprintf(stdout, "Open this in a browser, sign in as %s (by hand: this never sees the password) and allow:\n\n%s\n\n"+
		"Waiting for the browser to come back to %s, or paste the address it landed on here:\n",
		account, consentURL(c, redirect, account, state, verifier, scopes), redirect)
	code, err := codeFrom(<-got, state)
	if err != nil {
		return err
	}
	refresh, err := exchange(&http.Client{Timeout: 30 * time.Second}, c, code, verifier, redirect, account)
	if err != nil {
		return err
	}
	if err := writeJourneyEnv(out, c, account, refresh); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Stored the refresh token for %s in %s (mode 0600; it is not printed).\n", account, out)
	return nil
}
