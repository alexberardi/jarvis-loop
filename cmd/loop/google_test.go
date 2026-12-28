package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeGoogle is Google's token and profile endpoints: it checks the PKCE verifier against the
// challenge the consent URL carried and answers for email.
func fakeGoogle(t *testing.T, email string, refresh string) {
	t.Helper()
	var mu sync.Mutex
	var challenge string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/auth": // the test hands the consent URL here only to learn its challenge
			challenge = r.URL.Query().Get("code_challenge")
		case "/token":
			r.ParseForm()
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "the-code" || r.Form.Get("client_secret") != "csecret" ||
				base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access_token": "acc", "refresh_token": refresh})
		case "/profile":
			if r.Header.Get("Authorization") != "Bearer acc" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"emailAddress": email})
		}
	}))
	t.Cleanup(srv.Close)
	old := [3]string{googleAuthURL, googleTokenURL, googleProfileURL}
	googleAuthURL, googleTokenURL, googleProfileURL = srv.URL+"/auth", srv.URL+"/token", srv.URL+"/profile"
	t.Cleanup(func() { googleAuthURL, googleTokenURL, googleProfileURL = old[0], old[1], old[2] })
}

// consent runs the command; answer gets the consent URL it printed and plays the user's part.
func consent(t *testing.T, answer func(u *url.URL, paste io.Writer)) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	client := filepath.Join(dir, "client.json")
	os.WriteFile(client, []byte(`{"installed":{"client_id":"cid","client_secret":"csecret"}}`), 0o600)
	out := filepath.Join(dir, "conf", "google-journey.env")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var printed bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(io.TeeReader(outR, &printed))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), googleAuthURL) {
				u, _ := url.Parse(sc.Text())
				http.Get(u.String()) // the fake learns the PKCE challenge
				answer(u, inW)
			}
		}
	}()
	var errb bytes.Buffer
	code := googleConsent([]string{"--client", client, "--out", out}, inR, outW, &errb)
	outW.Close()
	inW.Close()
	<-done
	return code, printed.String() + errb.String(), out
}

func TestGoogleConsentStoresOnlyTheTestAccountsToken(t *testing.T) {
	const refresh = "1//refresh-token-secret"
	fakeGoogle(t, "JarvisAutomationTest@gmail.com", refresh)

	for name, answer := range map[string]func(*url.URL, io.Writer){
		"browser comes back": func(u *url.URL, _ io.Writer) {
			q := u.Query()
			if q.Get("login_hint") != defaultJourneyAccount || q.Get("access_type") != "offline" || q.Get("prompt") != "consent" ||
				q.Get("code_challenge_method") != "S256" || !strings.Contains(q.Get("scope"), "gmail.insert") {
				t.Errorf("consent URL = %s", u)
			}
			http.Get(q.Get("redirect_uri") + "?state=" + url.QueryEscape(q.Get("state")) + "&code=the-code")
		},
		"address pasted": func(u *url.URL, paste io.Writer) {
			io.WriteString(paste, u.Query().Get("redirect_uri")+"?state="+url.QueryEscape(u.Query().Get("state"))+"&code=the-code&scope=x\n")
		},
		"bare code pasted": func(_ *url.URL, paste io.Writer) { io.WriteString(paste, "the-code\n") },
		"browser retries": func(u *url.URL, _ io.Writer) {
			back := u.Query().Get("redirect_uri") + "?state=" + url.QueryEscape(u.Query().Get("state")) + "&code=the-code"
			var wg sync.WaitGroup // extra redirects must not block the handler and hang the shutdown
			for range 8 {
				wg.Go(func() { http.Get(back) })
			}
			wg.Wait()
		},
	} {
		t.Run(name, func(t *testing.T) {
			code, printed, out := consent(t, answer)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, printed)
			}
			if strings.Contains(printed, refresh) {
				t.Errorf("the refresh token was printed: %s", printed)
			}
			fi, err := os.Stat(out)
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("env file: %v %v", fi, err)
			}
			b, _ := os.ReadFile(out)
			for _, want := range []string{"GOOGLE_REFRESH_TOKEN=" + refresh + "\n", "GOOGLE_CLIENT_ID=cid\n", "GOOGLE_JOURNEY_ACCOUNT=" + defaultJourneyAccount + "\n"} {
				if !strings.Contains(string(b), want) {
					t.Errorf("env file lacks %q:\n%s", want, b)
				}
			}
		})
	}
}

func TestGoogleConsentRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		email, refresh string
		answer         func(*url.URL, io.Writer)
		want           string
	}{
		"another account":  {"someone.real@gmail.com", "r", func(_ *url.URL, p io.Writer) { io.WriteString(p, "the-code\n") }, "signed in as someone.real@gmail.com"},
		"no refresh token": {defaultJourneyAccount, "", func(_ *url.URL, p io.Writer) { io.WriteString(p, "the-code\n") }, "no refresh token"},
		"forged state": {defaultJourneyAccount, "r", func(u *url.URL, p io.Writer) {
			io.WriteString(p, u.Query().Get("redirect_uri")+"?state=other&code=the-code\n")
		}, "state is not this run's"},
		"consent denied": {defaultJourneyAccount, "r", func(u *url.URL, p io.Writer) {
			io.WriteString(p, u.Query().Get("redirect_uri")+"?error=access_denied&state="+url.QueryEscape(u.Query().Get("state"))+"\n")
		}, "access_denied"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeGoogle(t, tc.email, tc.refresh)
			code, printed, out := consent(t, tc.answer)
			if code != 1 || !strings.Contains(printed, tc.want) {
				t.Errorf("exit %d, want 1 and %q in:\n%s", code, tc.want, printed)
			}
			if _, err := os.Stat(out); err == nil {
				t.Errorf("an env file was written")
			}
		})
	}
}

func TestGoogleConsentNeedsNoLoopToken(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"google-consent"}, func(string) string { return "" }, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--client FILE") || strings.Contains(errb.String(), "LOOP_TOKEN") {
		t.Errorf("exit %d: %s", code, errb.String())
	}
}
