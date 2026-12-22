package web

import (
	"errors"
	"html/template"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/alexberardi/jarvis-loop/internal/api"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// The requests pages (docs/phases/10-goals.md D8): a plain "What would you like Jarvis to do?"
// box, and the person's requests in plain words. They show no item numbers, PRs, stages or repo
// names. Filing a request only lands it in the user's inbox (the brief); nothing here files an item.

// filer is who a request is filed as and whose requests the pages list: an Access person's email,
// a token's actor. A collaborator sees their own; the user sees everyone's ("" lists all).
func filer(pr api.Principal) (by, list string) {
	if pr.Kind == KindCollaborator {
		return pr.Name, pr.Name
	}
	if strings.Contains(pr.Name, "@") {
		return pr.Name, ""
	}
	return pr.Actor(), ""
}

type requestRow struct {
	store.Request
	Name string
	When string
}

func (p *page) requestRows(r *http.Request) ([]requestRow, bool, error) {
	pr := principalOf(r)
	_, list := filer(pr)
	reqs, err := p.st.Requests(r.Context(), list, false)
	if err != nil {
		return nil, false, err
	}
	rows := make([]requestRow, len(reqs))
	// Newest first.
	for i, q := range reqs {
		rows[len(reqs)-1-i] = requestRow{Request: q, Name: store.DisplayName(q.By), When: q.CreatedAt.Format("Jan 2, 2006")}
	}
	return rows, list == "", nil
}

func (p *page) requests(w http.ResponseWriter, r *http.Request) {
	rows, everyone, err := p.requestRows(r)
	if err != nil {
		p.fail(w, err)
		return
	}
	p.render(w, map[string]any{"Page": "requests", "Rows": rows, "Everyone": everyone,
		"Sent": r.URL.Query().Get("sent") == "1", "Max": store.MaxRequestText})
}

// progress is each request's status in plain words. Screenshots and recordings of a done request
// join it with the goal report (phase 10 piece 4): they belong in requestRow, from the feature.
func (p *page) progress(w http.ResponseWriter, r *http.Request) {
	rows, everyone, err := p.requestRows(r)
	if err != nil {
		p.fail(w, err)
		return
	}
	p.render(w, map[string]any{"Page": "progress", "Rows": rows, "Everyone": everyone})
}

func (p *page) fileRequest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(r.PostForm.Get("text"))
	if text == "" || utf8.RuneCountInString(text) > store.MaxRequestText {
		http.Error(w, "a request is 1 to 4000 characters", http.StatusBadRequest)
		return
	}
	by, _ := filer(principalOf(r))
	if _, err := p.st.AddRequest(r.Context(), by, text); err != nil {
		if pe := (*pipeline.Error)(nil); errors.As(err, &pe) {
			http.Error(w, pe.Message, http.StatusBadRequest)
			return
		}
		p.fail(w, err)
		return
	}
	http.Redirect(w, r, "/requests?sent=1", http.StatusSeeOther)
}

func (p *page) render(w http.ResponseWriter, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := requestsTmpl.Execute(w, data); err != nil {
		p.log.Error("render requests", "err", err)
	}
}

var requestsTmpl = template.Must(template.New("requests").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{if eq .Page "progress"}}Progress{{else}}Requests{{end}} · Jarvis</title>
<style>
:root { --bg: #fafaf9; --fg: #1c1917; --muted: #78716c; --line: #e7e5e4; --card: #fff; --accent: #2563eb; --ok: #15803d; }
@media (prefers-color-scheme: dark) {
  :root { --bg: #1c1917; --fg: #f5f5f4; --muted: #a8a29e; --line: #44403c; --card: #292524; --accent: #60a5fa; --ok: #4ade80; }
}
* { box-sizing: border-box; }
body { margin: 0; padding: 16px; background: var(--bg); color: var(--fg); font: 16px/1.5 system-ui, sans-serif; }
main { max-width: 640px; margin: 0 auto; }
nav { display: flex; gap: 16px; margin-bottom: 16px; }
nav a { color: var(--accent); text-decoration: none; }
nav a[aria-current] { color: var(--fg); font-weight: 600; }
h1 { font-size: 22px; margin: 0 0 12px; }
h2 { font-size: 16px; margin: 24px 0 8px; }
label { display: block; font-weight: 600; margin-bottom: 6px; }
textarea { width: 100%; min-height: 120px; font: inherit; padding: 8px; border: 1px solid var(--line); border-radius: 8px; background: var(--card); color: var(--fg); }
button { font: inherit; margin-top: 8px; padding: 6px 18px; border-radius: 8px; border: 0; background: var(--accent); color: #fff; cursor: pointer; }
.note { background: var(--card); border: 1px solid var(--line); border-left: 4px solid var(--ok); border-radius: 8px; padding: 8px 12px; margin-bottom: 12px; }
ul { list-style: none; padding: 0; margin: 0; }
li { background: var(--card); border: 1px solid var(--line); border-radius: 8px; padding: 10px 12px; margin-bottom: 8px; }
.text { white-space: pre-wrap; overflow-wrap: anywhere; }
.meta { color: var(--muted); font-size: 14px; }
.status { font-weight: 600; }
.empty { color: var(--muted); }
</style>
</head>
<body>
<main>
<nav><a href="/requests"{{if eq .Page "requests"}} aria-current="page"{{end}}>Ask</a><a href="/progress"{{if eq .Page "progress"}} aria-current="page"{{end}}>Progress</a></nav>
{{if eq .Page "requests"}}
<h1>Requests</h1>
{{if .Sent}}<p class="note" role="status">Thanks — it's in.</p>{{end}}
<form method="post" action="/requests">
  <label for="text">What would you like Jarvis to do?</label>
  <textarea id="text" name="text" required maxlength="{{.Max}}"></textarea>
  <button type="submit">Send</button>
</form>
<h2>{{if .Everyone}}All requests{{else}}Your requests{{end}}</h2>
{{if not .Rows}}<p class="empty">None yet.</p>{{end}}
<ul>
{{range .Rows}}<li><div class="text">{{.Text}}</div><div class="meta">{{if $.Everyone}}{{.Name}} · {{end}}{{.When}}</div></li>
{{end}}</ul>
{{else}}
<h1>Progress</h1>
{{if not .Rows}}<p class="empty">Nothing asked yet. <a href="/requests">Ask Jarvis for something.</a></p>{{end}}
<ul>
{{range .Rows}}<li><div class="status">{{.Status}}</div><div class="text">{{.Text}}</div>{{if .CloseNote}}<div class="text">{{.CloseNote}}</div>{{end}}<div class="meta">{{if $.Everyone}}{{.Name}} · {{end}}asked {{.When}}</div></li>
{{end}}</ul>
{{end}}
</main>
</body>
</html>
`))
