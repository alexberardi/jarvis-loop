package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/api"
	"github.com/alexberardi/jarvis-loop/internal/clock"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

var newYork, _ = time.LoadLocation(store.OrchDayZone)

func ny(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, newYork)
}

// reviewSetup is boardSetup with the fake clock it shares with the store, at t.
func reviewSetup(t *testing.T, at time.Time) (*httptest.Server, *store.Store, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(at)
	st, err := store.Open(t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	toks, err := api.ParseTokens(strings.NewReader(userTok + "\tuser\talex\n" + boardTok + "\tboard\tphone\n"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewBoard(st, toks, slog.New(slog.DiscardHandler), BoardConfig{Clock: clk, LinkBase: "https://loop.example/"}))
	t.Cleanup(srv.Close)
	return srv, st, clk
}

// setClock moves the fake clock to t (back too: the tests place items on given days).
func setClock(clk *clock.Fake, t time.Time) { clk.Advance(t.Sub(clk.Now())) }

const qaMP4 = "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isomframes"

type doneHow struct {
	video       bool   // an MP4 (in the QA run with qa, else in the build)
	qa          bool   // through qa: a QA run's verdict, with the MP4 or a test log
	afterTriage func() // runs between triage and build (to age the video)
}

// toDone drives a new item to done through the store's exported calls, the whole way at the
// clock's time (unless afterTriage moves it).
func toDone(t *testing.T, st *store.Store, title string, how doneHow) int64 {
	t.Helper()
	ctx := context.Background()
	it, err := st.AddItem(ctx, "user:alex", store.NewItem{Title: title, Repo: "o/r", Ask: "make " + title + " work"})
	if err != nil {
		t.Fatal(err)
	}
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	// Only a QA run names its stage; the rest claim what the item is at, as toMergedBuild does.
	claimFor := func(stage pipeline.Stage) pipeline.ClaimRequest {
		req := pipeline.ClaimRequest{Runner: "devbox", Agent: string(stage)} // the reviewer is not the builder
		if stage == pipeline.QA {
			req.Stages = []pipeline.Stage{pipeline.QA}
		}
		return req
	}
	step := func(stage pipeline.Stage, out pipeline.Outcome, f map[string]string, paths []string, file, body string) {
		t.Helper()
		c, err := st.Claim(ctx, "devbox", claimFor(stage))
		if err != nil || c == nil || c.Item.ID != it.ID {
			t.Fatalf("claim %s: %+v %v", stage, c, err)
		}
		if file != "" {
			if _, err := st.AddEvidence(ctx, "devbox", it.ID, "evidence", file, strings.NewReader(body)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.Advance(ctx, "devbox", it.ID, out, f, paths); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	buildFile, buildBody := "run.log", "ok\n"
	if how.video && !how.qa {
		buildFile, buildBody = "qa.mp4", qaMP4
	}
	step(pipeline.Triage, pipeline.Reproduced, map[string]string{"area": "a", "size": "S", "risk": "normal", "resources": ""}, nil, buildFile, buildBody)
	if how.afterTriage != nil {
		how.afterTriage()
	}
	step(pipeline.Build, pipeline.PROpened, map[string]string{"repo": "o/r", "pr": "7", "branch": "loop/x", "head_sha": sha}, []string{"M x.go"}, "run.log", "ok\n")
	step(pipeline.Review, pipeline.Approved, map[string]string{"summary": "ok", "head_sha": sha}, nil, "", "")
	merged := map[string]string{"merge_sha": "ffffffffffffffffffffffffffffffffffffffff", "head_sha": sha}
	if how.qa {
		merged["needs_qa"] = "true"
	}
	step(pipeline.Land, pipeline.Merged, merged, []string{"M x.go"}, "", "")
	if how.qa {
		file, body := "test.log", "PASS\n"
		if how.video {
			file, body = "qa.mp4", qaMP4
		}
		step(pipeline.QA, pipeline.QAPassed, map[string]string{"summary": title + " works"}, nil, file, body)
	}
	if d, err := st.GetItem(ctx, it.ID); err != nil || d.Item.Stage != pipeline.Done {
		t.Fatalf("#%d not done: %+v %v", it.ID, d.Item, err)
	}
	return it.ID
}

// itemSection is item n's part of the review page ("" when it has none).
func itemSection(body string, n int64) string {
	start := strings.Index(body, fmt.Sprintf(`<section id="item-%d">`, n))
	if start < 0 {
		return ""
	}
	end := strings.Index(body[start:], "</section>")
	return body[start : start+end]
}

func TestReviewDays(t *testing.T) {
	days := reviewDays(ny(2026, 12, 23, 15, 0).UTC(), newYork)
	if len(days) != 14 || !days[13].Equal(ny(2026, 12, 23, 0, 0)) || !days[0].Equal(ny(2026, 12, 10, 0, 0)) {
		t.Fatalf("days %v", days)
	}
	// 2026-11-01 is New York's fall back: every entry is still a local midnight.
	days = reviewDays(ny(2026, 11, 5, 0, 30), newYork)
	if !days[0].Equal(ny(2026, 10, 23, 0, 0)) || !days[13].Equal(ny(2026, 11, 5, 0, 0)) {
		t.Fatalf("days %v", days)
	}
	for _, d := range days {
		if l := d.In(newYork); l.Hour() != 0 || l.Minute() != 0 {
			t.Errorf("%v is not a midnight", l)
		}
	}
}

// Goal scenarios 1–3 and 7: today's page, videos first, the no-video list with each reason, the
// New York day boundary and the 14-day strip.
func TestReviewPage(t *testing.T) {
	srv, st, clk := reviewSetup(t, ny(2026, 12, 2, 12, 0))
	// Its MP4 is made 21 days before it reaches done today: expired.
	expired := toDone(t, st, "old video", doneHow{video: true, afterTriage: func() { setClock(clk, ny(2026, 12, 23, 0, 5)) }})
	setClock(clk, ny(2026, 12, 18, 10, 0))
	toDone(t, st, "five days ago", doneHow{})
	setClock(clk, ny(2026, 12, 22, 23, 50))
	late := toDone(t, st, "late yesterday", doneHow{})
	setClock(clk, ny(2026, 12, 23, 0, 10))
	early := toDone(t, st, "early today", doneHow{})
	setClock(clk, ny(2026, 12, 23, 9, 0))
	v1 := toDone(t, st, "alarm", doneHow{video: true, qa: true})
	logOnly := toDone(t, st, "parser", doneHow{qa: true})
	v2 := toDone(t, st, "timer", doneHow{video: true, qa: true})
	setClock(clk, ny(2026, 12, 23, 15, 0))
	if _, err := st.ExpireVideos(context.Background()); err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: "loop_board", Value: boardTok}

	resp, body := get(t, srv.URL+"/board/review", cookie)
	if resp.StatusCode != 200 {
		t.Fatalf("review: %d %s", resp.StatusCode, body)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"media-src 'self'", "form-action 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("csp %q lacks %q", csp, want)
		}
	}
	noVideo := strings.Index(body, "No video (3)")
	if noVideo < 0 {
		t.Fatalf("no no-video list:\n%s", body)
	}
	for _, id := range []int64{v1, v2} {
		s := itemSection(body, id)
		video := fmt.Sprintf(`<video controls preload="metadata" src="/board/items/%d/evidence/`, id)
		if !strings.Contains(s, video) || !strings.Contains(s, "QA: ") || !strings.Contains(s, "<pre>make ") {
			t.Errorf("#%d's section:\n%s", id, s)
		}
		if i := strings.Index(body, video); i > noVideo {
			t.Errorf("#%d's video is below the no-video list", id)
		}
	}
	if strings.Index(body, itemSection(body, v1)) > strings.Index(body, itemSection(body, v2)) {
		t.Error("videos not in done order")
	}
	for id, why := range map[int64]string{logOnly: "test output only", expired: "video expired", early: "no QA run"} {
		if want := fmt.Sprintf(`#%d `, id); !strings.Contains(body[noVideo:], want) {
			t.Errorf("#%d not in the no-video list", id)
		}
		line := body[noVideo:][strings.Index(body[noVideo:], fmt.Sprintf(`/board/items/%d"`, id)):]
		if line = line[:strings.Index(line, "</li>")]; !strings.Contains(line, "no video: "+why) {
			t.Errorf("#%d: %q, want %q", id, line, why)
		}
	}
	if strings.Contains(body, fmt.Sprintf(`/board/items/%d"`, late)) {
		t.Error("yesterday 23:50's item is on today's page")
	}
	if strings.Count(body, `<a href="/board/review?day=`) != 14 {
		t.Errorf("strip: %d day links", strings.Count(body, `<a href="/board/review?day=`))
	}
	for day, n := range map[string]int{"2026-12-23": 5, "2026-12-22": 1, "2026-12-18": 1, "2026-12-10": 0, "2026-12-20": 0} {
		link := `<a href="/board/review?day=` + day + `"`
		i := strings.Index(body, link)
		if i < 0 {
			t.Errorf("no link to %s", day)
			continue
		}
		a := body[i : i+strings.Index(body[i:], "</a>")]
		if !strings.Contains(a, fmt.Sprintf("<b>%d</b>", n)) {
			t.Errorf("%s: %q, want count %d", day, a, n)
		}
		if day == "2026-12-23" && !strings.Contains(a, "today") {
			t.Errorf("today not marked: %q", a)
		}
	}
	if strings.Contains(body, "<form") {
		t.Error("the board token sees review forms")
	}

	_, body = get(t, srv.URL+"/board/review?day=2026-12-22", cookie)
	if !strings.Contains(body, fmt.Sprintf(`/board/items/%d"`, late)) || strings.Contains(body, fmt.Sprintf(`/board/items/%d"`, early)) {
		t.Errorf("yesterday's page:\n%s", body)
	}
	_, body = get(t, srv.URL+"/board/review?day=2026-12-19", cookie)
	if !strings.Contains(body, "Nothing reached done on this day.") {
		t.Errorf("empty day:\n%s", body)
	}
	for _, day := range []string{"2026-12-09", "2026-12-24", "yesterday"} {
		if resp, _ := get(t, srv.URL+"/board/review?day="+day, cookie); resp.StatusCode != 404 {
			t.Errorf("?day=%s: %d, want 404", day, resp.StatusCode)
		}
	}
}

// Goal scenarios 4–6: As expected and Not what I expected, the user's token only.
func TestReviewActions(t *testing.T) {
	srv, st, clk := reviewSetup(t, ny(2026, 12, 23, 9, 0))
	ctx := context.Background()
	verified := toDone(t, st, "alarm", doneHow{video: true, qa: true})
	unproven := toDone(t, st, "timer", doneHow{video: true})
	wrong := toDone(t, st, "button", doneHow{video: true, qa: true})
	setClock(clk, ny(2026, 12, 23, 15, 0))
	board := &http.Cookie{Name: "loop_board", Value: boardTok}
	user := &http.Cookie{Name: "loop_board", Value: userTok}
	day := url.Values{"day": {"2026-12-23"}}

	if _, body := get(t, srv.URL+"/board/review", board); strings.Contains(body, "<form") {
		t.Error("the board token sees forms")
	}
	for _, act := range []string{"expected", "reopen"} {
		f := url.Values{"day": {"2026-12-23"}, "words": {"x"}}
		if resp, _ := postForm(t, fmt.Sprintf("%s/board/review/%d/%s", srv.URL, verified, act), board, f); resp.StatusCode != 403 {
			t.Errorf("board token %s: %d, want 403", act, resp.StatusCode)
		}
	}
	_, body := get(t, srv.URL+"/board/review", user)
	if s := itemSection(body, verified); !strings.Contains(s, `action="/board/review/`) || !strings.Contains(s, fmt.Sprintf(`name="next" value="%d"`, unproven)) {
		t.Errorf("the user's forms:\n%s", s)
	}

	// As expected on an agent-verified item: it stays verified, reviewed by you; on to the next.
	f := url.Values{"day": {"2026-12-23"}, "next": {fmt.Sprint(unproven)}}
	resp, _ := postForm(t, fmt.Sprintf("%s/board/review/%d/expected", srv.URL, verified), user, f)
	if want := fmt.Sprintf("/board/review?day=2026-12-23#item-%d", unproven); resp.StatusCode != 303 || resp.Header.Get("Location") != want {
		t.Fatalf("expected: %d %q, want 303 %q", resp.StatusCode, resp.Header.Get("Location"), want)
	}
	if d, _ := st.GetItem(ctx, verified); d.Item.Verify != pipeline.DoneVerified {
		t.Errorf("verify %q", d.Item.Verify)
	}
	_, body = get(t, srv.URL+"/board/review", user)
	if s := itemSection(body, verified); !strings.Contains(s, "reviewed by you") || strings.Contains(s, "<form") {
		t.Errorf("reviewed section:\n%s", s)
	}
	if _, item := get(t, fmt.Sprintf("%s/board/items/%d", srv.URL, verified), user); !strings.Contains(item, "reviewed by you") {
		t.Error("the item page lacks reviewed by you")
	}

	// As expected on an unproven item verifies it.
	if resp, _ := postForm(t, fmt.Sprintf("%s/board/review/%d/expected", srv.URL, unproven), user, day); resp.StatusCode != 303 || resp.Header.Get("Location") != "/board/review?day=2026-12-23" {
		t.Fatalf("expected unproven: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if d, _ := st.GetItem(ctx, unproven); d.Item.Verify != pipeline.DoneVerified || d.Item.VerifyReason != "verified by the user" {
		t.Errorf("unproven after As expected: %q %q", d.Item.Verify, d.Item.VerifyReason)
	}

	// Not what I expected: empty words are refused; a sentence files a P2 follow-up.
	empty := url.Values{"day": {"2026-12-23"}, "words": {"  \n"}}
	if resp, _ := postForm(t, fmt.Sprintf("%s/board/review/%d/reopen", srv.URL, wrong), user, empty); resp.StatusCode != 400 {
		t.Errorf("empty words: %d", resp.StatusCode)
	}
	if d, _ := st.GetItem(ctx, wrong); d.Item.Verify != pipeline.DoneVerified || store.ReviewOf(d).Reopened != 0 {
		t.Errorf("empty words changed the item: %+v", d.Item)
	}
	words := url.Values{"day": {"2026-12-23"}, "next": {"0"}, "words": {"the button is on the wrong screen"}}
	if resp, _ := postForm(t, fmt.Sprintf("%s/board/review/%d/reopen", srv.URL, wrong), user, words); resp.StatusCode != 303 || resp.Header.Get("Location") != "/board/review?day=2026-12-23" {
		t.Fatalf("reopen: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	d, _ := st.GetItem(ctx, wrong)
	r := store.ReviewOf(d)
	if d.Item.Verify != pipeline.DoneFailed || r.Reopened == 0 {
		t.Fatalf("reopened: %+v %+v", d.Item, r)
	}
	filed, err := st.GetItem(ctx, r.Reopened)
	link := fmt.Sprintf("https://loop.example/board/items/%d/evidence/%d", wrong, r.Video.N)
	if err != nil || filed.Item.ReopenOf != wrong || filed.Item.Priority != "P2" ||
		!strings.Contains(filed.Item.Ask, "the button is on the wrong screen") || !strings.Contains(filed.Item.Ask, link) {
		t.Errorf("filed: %+v %v", filed.Item, err)
	}
	_, body = get(t, srv.URL+"/board/review", user)
	s := itemSection(body, wrong)
	if !strings.Contains(s, fmt.Sprintf(`not as expected: filed <a href="/board/items/%d">#%d</a>`, r.Reopened, r.Reopened)) || strings.Contains(s, "<form") {
		t.Errorf("reopened section:\n%s", s)
	}
}
