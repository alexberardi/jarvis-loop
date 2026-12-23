package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/api"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// The day's video review (docs/decisions/2026-12-23-video-review.md): the items that reached
// done on a New York day, videos first, with the user's "As expected" and "Not what I expected".

// reviewCSP plays the videos and lets the page's own forms post to it.
const reviewCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; media-src 'self'; form-action 'self'; frame-ancestors 'none'"

const dayLayout = "2006-01-02"

// reviewDays returns the local midnights of today and the 13 days before, oldest first.
func reviewDays(now time.Time, loc *time.Location) []time.Time {
	y, m, d := now.In(loc).Date()
	days := make([]time.Time, 0, 14)
	for i := 13; i >= 0; i-- {
		days = append(days, time.Date(y, m, d-i, 0, 0, 0, 0, loc))
	}
	return days
}

type reviewDay struct {
	Day, Label    string
	Count         int
	Today, Chosen bool
}

type reviewItem struct {
	Item   pipeline.Item
	Review store.DayReview
	Next   int64 // the next video item (0: none)
}

type reviewData struct {
	Day     string
	Label   string
	Days    []reviewDay
	Videos  []reviewItem
	NoVideo []reviewItem
	CanAct  bool
}

func (p *boardPage) review(w http.ResponseWriter, r *http.Request) {
	loc := p.cfg.Location
	days := reviewDays(p.cfg.Clock.Now(), loc)
	today := days[len(days)-1]
	chosen := today
	if q := r.URL.Query().Get("day"); q != "" {
		d, err := time.ParseInLocation(dayLayout, q, loc)
		if err != nil || d.Before(days[0]) || d.After(today) {
			http.Error(w, "the review covers the last 14 days", http.StatusNotFound)
			return
		}
		chosen = d
	}
	y, m, d := today.Date()
	done, err := p.st.DoneBetween(r.Context(), days[0], time.Date(y, m, d+1, 0, 0, 0, 0, loc))
	if err != nil {
		p.fail(w, err)
		return
	}
	key := chosen.Format(dayLayout)
	counts := map[string]int{}
	v := reviewData{Day: key, Label: chosen.Format("Monday 2 January"), CanAct: p.principal(r).Kind == api.KindUser}
	for _, da := range done {
		k := da.At.In(loc).Format(dayLayout)
		counts[k]++
		if k != key {
			continue
		}
		dt, err := p.st.GetItem(r.Context(), da.ID)
		if err != nil {
			p.fail(w, err)
			return
		}
		ri := reviewItem{Item: dt.Item, Review: store.ReviewOf(dt)}
		if ri.Review.Video != nil {
			if n := len(v.Videos); n > 0 {
				v.Videos[n-1].Next = ri.Item.ID
			}
			v.Videos = append(v.Videos, ri)
		} else {
			v.NoVideo = append(v.NoVideo, ri)
		}
	}
	for _, day := range days {
		k := day.Format(dayLayout)
		v.Days = append(v.Days, reviewDay{Day: k, Label: day.Format("Mon 2"), Count: counts[k], Today: day.Equal(today), Chosen: k == key})
	}
	w.Header().Set("Content-Security-Policy", reviewCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := reviewTmpl.Execute(w, v); err != nil {
		p.log.Error("render review", "err", err)
	}
}

// reviewForm reads a review post: the item, the user's principal and the parsed form; false
// when it already answered.
func (p *boardPage) reviewForm(w http.ResponseWriter, r *http.Request) (int64, api.Principal, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return 0, api.Principal{}, false
	}
	pr := p.principal(r)
	if pr.Kind != api.KindUser {
		http.Error(w, "only the user's token may review", http.StatusForbidden)
		return 0, pr, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return 0, pr, false
	}
	return id, pr, true
}

// reviewed is "As expected".
func (p *boardPage) reviewed(w http.ResponseWriter, r *http.Request) {
	id, pr, ok := p.reviewForm(w, r)
	if !ok {
		return
	}
	if _, err := p.st.Reviewed(r.Context(), pr.Actor(), id); err != nil {
		p.refused(w, err)
		return
	}
	p.backToReview(w, r)
}

// reopen is "Not what I expected": the words, with the video's link, are the follow-up's ask.
func (p *boardPage) reopen(w http.ResponseWriter, r *http.Request) {
	id, pr, ok := p.reviewForm(w, r)
	if !ok {
		return
	}
	words := strings.TrimSpace(r.PostForm.Get("words"))
	if words == "" {
		http.Error(w, "say what is wrong: the words are the new item's ask", http.StatusBadRequest)
		return
	}
	d, err := p.st.GetItem(r.Context(), id)
	if err != nil {
		p.refused(w, err)
		return
	}
	if v := store.ReviewOf(d).Video; v != nil {
		words += fmt.Sprintf("\n\nQA video of #%d: %s/board/items/%d/evidence/%d", id, strings.TrimRight(p.cfg.LinkBase, "/"), id, v.N)
	}
	if _, _, err := p.st.Reopen(r.Context(), pr.Actor(), id, words); err != nil {
		p.refused(w, err)
		return
	}
	p.backToReview(w, r)
}

// backToReview sends the browser back to the posted day's page, at the next video.
func (p *boardPage) backToReview(w http.ResponseWriter, r *http.Request) {
	day := r.PostForm.Get("day")
	if _, err := time.Parse(dayLayout, day); err != nil {
		day = p.cfg.Clock.Now().In(p.cfg.Location).Format(dayLayout)
	}
	to := "/board/review?day=" + day
	if n, err := strconv.ParseInt(r.PostForm.Get("next"), 10, 64); err == nil && n > 0 {
		to += "#item-" + strconv.FormatInt(n, 10)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}
