package loopd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/access"
	"github.com/alexberardi/jarvis-loop/internal/access/accesstest"
	"github.com/alexberardi/jarvis-loop/internal/api"
	"github.com/alexberardi/jarvis-loop/internal/clock"
	"github.com/alexberardi/jarvis-loop/internal/store"
	"github.com/alexberardi/jarvis-loop/internal/web"
)

const (
	siteUserTok  = "user-token-0123456789abcdef"
	siteBoardTok = "board-token-0123456789abcdef"
	siteRunTok   = "runner-token-0123456789abcdef"
)

var siteNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

type siteEnv struct {
	t    *testing.T
	srv  *httptest.Server
	st   *store.Store
	team *accesstest.Fake
	logs *bytes.Buffer
}

func newSite(t *testing.T, on, required bool) *siteEnv {
	t.Helper()
	clk := clock.NewFake(siteNow)
	st, err := store.Open(t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	toks, _ := api.ParseTokens(strings.NewReader(siteUserTok + "\tuser\talex\n" + siteBoardTok + "\tboard\tphone\n" + siteRunTok + "\trunner\tdevbox\n"))
	team := accesstest.New(t)
	cfg := web.BoardConfig{Clock: clk}
	if on {
		people := access.People{"alex@example.com": access.RoleUser, "sam@example.com": access.RoleCollaborator}
		cfg.Site = web.Site{Access: team.Verifier(t, people, clk), Required: required}
	}
	logs := &bytes.Buffer{}
	srv := httptest.NewServer(Handler(st, toks, slog.New(slog.NewJSONHandler(logs, nil)), cfg, nil))
	t.Cleanup(srv.Close)
	return &siteEnv{t: t, srv: srv, st: st, team: team, logs: logs}
}

// who signs a request in: "" nobody, "token" the user token as the page wants it (basic auth, or
// the board's cookie), "board" the board token's cookie, "alex"/"sam"/"stranger" an Access
// assertion, "expired" a stale one.
func (e *siteEnv) send(who, method, path string, form url.Values) (int, string) {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	board := strings.HasPrefix(path, "/board")
	switch who {
	case "token":
		if board {
			req.AddCookie(&http.Cookie{Name: web.BoardCookie, Value: siteUserTok})
		} else {
			req.SetBasicAuth("", siteUserTok)
		}
	case "board":
		req.AddCookie(&http.Cookie{Name: web.BoardCookie, Value: siteBoardTok})
	case "alex", "sam", "stranger":
		req.Header.Set(access.Header, e.team.Sign(accesstest.Claims(who+"@example.com", siteNow)))
	case "alex-cookie":
		req.AddCookie(&http.Cookie{Name: access.Cookie, Value: e.team.Sign(accesstest.Claims("alex@example.com", siteNow))})
	case "expired":
		c := accesstest.Claims("alex@example.com", siteNow)
		c["exp"] = siteNow.Add(-time.Hour).Unix()
		req.Header.Set(access.Header, e.team.Sign(c))
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

type route struct {
	method, path string
	form         url.Values
	ok           int
	collab       bool
}

var siteRoutes = []route{
	{"GET", "/", nil, 200, false},
	{"POST", "/ui/control", url.Values{"active_agents": {"2"}, "action": {"set"}}, 303, false},
	{"GET", "/board", nil, 200, false},
	{"GET", "/board/flow", nil, 200, false},
	{"POST", "/board/regressions/tonight", url.Values{"on": {"0"}}, 404, false}, // reached: nothing scheduled to cancel
	{"GET", "/requests", nil, 200, true},
	{"POST", "/requests", url.Values{"text": {"water the plants"}}, 303, true},
	{"GET", "/progress", nil, 200, true},
}

func TestSiteRoleGating(t *testing.T) {
	for _, tc := range []struct {
		name         string
		on, required bool
		who          string
		want         func(r route) int
	}{
		{"token, access off", false, false, "token", func(r route) int { return r.ok }},
		{"nobody, access off", false, false, "", func(route) int { return 401 }},
		{"access header ignored when off", false, false, "alex", func(route) int { return 401 }},
		{"token, access on", true, false, "token", func(r route) int { return r.ok }},
		{"access user", true, false, "alex", func(r route) int { return r.ok }},
		{"access user by cookie", true, false, "alex-cookie", func(r route) int { return r.ok }},
		{"access collaborator", true, false, "sam", func(r route) int {
			if r.collab {
				return r.ok
			}
			return 403
		}},
		{"not on the people list", true, false, "stranger", func(route) int { return 401 }},
		{"required refuses the user token", true, true, "token", func(route) int { return 401 }},
		{"required refuses no sign-in", true, true, "", func(route) int { return 401 }},
		{"required refuses an expired assertion", true, true, "expired", func(route) int { return 401 }},
		{"required takes the access user", true, true, "alex", func(r route) int { return r.ok }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSite(t, tc.on, tc.required)
			for _, r := range siteRoutes {
				if code, body := e.send(tc.who, r.method, r.path, r.form); code != tc.want(r) {
					t.Errorf("%s %s: %d, want %d: %s", r.method, r.path, code, tc.want(r), body)
				}
			}
		})
	}
}

func TestSiteBoardTokenAndRequired(t *testing.T) {
	e := newSite(t, true, true)
	if code, _ := e.send("board", "GET", "/board", nil); code != 401 {
		t.Fatalf("board cookie under --access-required: %d", code)
	}
	if code, _ := e.send("", "GET", "/board?t="+siteBoardTok, nil); code != 401 {
		t.Fatalf("?t= under --access-required: %d", code)
	}
	// The bearer API is untouched by the access flags.
	req, _ := http.NewRequest("GET", e.srv.URL+"/requests", nil)
	req.Header.Set("Authorization", "Bearer "+siteUserTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("API /requests: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	req, _ = http.NewRequest("GET", e.srv.URL+"/items", nil)
	req.Header.Set("Authorization", "Bearer "+siteRunTok)
	if resp, err = http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("runner API: %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestSiteNeverLogsTheEmail(t *testing.T) {
	e := newSite(t, true, false)
	e.send("alex", "GET", "/requests", nil)
	e.send("stranger", "GET", "/requests", nil)
	e.send("sam", "GET", "/board", nil)
	logs := e.logs.String()
	if strings.Contains(logs, "@example.com") || strings.Contains(logs, "eyJ") {
		t.Fatalf("logs hold an email or a token:\n%s", logs)
	}
	for _, want := range []string{`"actor":"user:access"`, `"actor":"collaborator:access"`, "access refused", "not on the people list"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
}

func TestSiteRequestsPages(t *testing.T) {
	e := newSite(t, true, false)
	ctx := context.Background()
	if code, body := e.send("sam", "POST", "/requests", url.Values{"text": {""}}); code != 400 {
		t.Fatalf("empty: %d %s", code, body)
	}
	if code, _ := e.send("sam", "POST", "/requests", url.Values{"text": {strings.Repeat("x", 4001)}}); code != 400 {
		t.Fatalf("too long: %d", code)
	}
	e.send("sam", "POST", "/requests", url.Values{"text": {"turn the porch light on at sunset"}})
	e.send("token", "POST", "/requests", url.Values{"text": {"a dark mode <b>now</b>"}})
	e.send("alex", "POST", "/requests", url.Values{"text": {"tidy the kitchen display"}})

	all, _ := e.st.Requests(ctx, "", false)
	if len(all) != 3 || all[0].By != "sam@example.com" || all[1].By != "user:alex" || all[2].By != "alex@example.com" {
		t.Fatalf("filed as: %+v", all)
	}
	// A request never becomes work by itself.
	if items, _ := e.st.ListItems(ctx, "", ""); len(items) != 0 {
		t.Fatalf("a request filed items: %+v", items)
	}

	code, body := e.send("sam", "GET", "/requests?sent=1", nil)
	if code != 200 || !strings.Contains(body, "Thanks — it's in") || !strings.Contains(body, "What would you like Jarvis to do?") ||
		!strings.Contains(body, "Your requests") || !strings.Contains(body, "porch light") || strings.Contains(body, "dark mode") {
		t.Fatalf("sam's requests page:\n%s", body)
	}
	code, body = e.send("alex", "GET", "/requests", nil)
	if code != 200 || !strings.Contains(body, "All requests") || !strings.Contains(body, "porch light") ||
		!strings.Contains(body, "&lt;b&gt;now&lt;/b&gt;") || strings.Contains(body, "Thanks") {
		t.Fatalf("alex's requests page:\n%s", body)
	}

	// Progress in plain words: heard, being planned, being built, done, closed with the note.
	e.st.SetRequestFeature(ctx, all[0].ID, "porch-light")
	it, err := e.st.AddItem(ctx, "user:alex", store.NewItem{Title: "porch light sunset rule", Repo: "", Feature: "porch-light", Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, body = e.send("sam", "GET", "/progress", nil); !strings.Contains(body, "Being planned") {
		t.Fatalf("planned:\n%s", body)
	}
	e.st.CloseRequest(ctx, all[1].ID, "already there: Settings, Theme")
	_, body = e.send("alex", "GET", "/progress", nil)
	for _, want := range []string{"Being planned", "Closed", "already there: Settings, Theme", "Heard"} {
		if !strings.Contains(body, want) {
			t.Errorf("progress lacks %q:\n%s", want, body)
		}
	}
	_, body, _ = strings.Cut(body, "</style>") // the colours are #hex
	for _, never := range []string{"#" + itoa(it.ID), "porch light sunset rule", "triage", "intake", "PR", "jarvis-"} {
		if strings.Contains(body, never) {
			t.Errorf("progress shows %q:\n%s", never, body)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// An Access sign-in acts as its display name: events (and so Slack) never carry the email.
func TestSiteEventsNameNoEmail(t *testing.T) {
	e := newSite(t, true, false)
	var evs []store.Event
	e.st.Subscribe(func(ev store.Event) { evs = append(evs, ev) })
	e.send("sam", "POST", "/requests", url.Values{"text": {"water the plants"}})
	e.send("alex", "POST", "/ui/control", url.Values{"active_agents": {"2"}, "action": {"set"}})
	actors := map[string]bool{}
	for _, ev := range evs {
		actors[ev.Actor] = true
		if strings.Contains(fmt.Sprint(ev), "@") {
			t.Errorf("event holds an email: %+v", ev)
		}
	}
	if !actors["collaborator:sam"] || !actors["user:alex"] {
		t.Fatalf("actors %v", actors)
	}
	// The collaborator's own list still finds the request by the email it was filed under.
	if _, body := e.send("sam", "GET", "/progress", nil); !strings.Contains(body, "water the plants") {
		t.Fatalf("sam's progress:\n%s", body)
	}
}
