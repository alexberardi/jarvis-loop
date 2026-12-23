package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Requests (docs/decisions/2026-12-22-site-access-and-requests.md, phase 10 D8): a person's "What
// would you like Jarvis to do?". A request lands in the user's inbox (the brief) and never in the
// build queue: only the user links it to a feature, which the items built for it carry, or
// closes it.

// KindRequest is the event of a new request (no item): the bot posts it in #loop. Its data holds
// the request id, the filer's display name and the text's start, never the email.
const KindRequest = "request"

// MaxRequestText caps a request.
const MaxRequestText = 4000

// Request statuses, in the words the site shows.
const (
	RequestHeard    = "Heard"
	RequestPlanned  = "Being planned"
	RequestBuilding = "Being built"
	RequestDone     = "Done"
	RequestClosed   = "Closed"
)

// CodeRequestClosed refuses changing a closed request.
const CodeRequestClosed = "request_closed"

// Request is one request with its status. Its JSON names the filer by display name only (By,
// an Access sign-in's email, stays inside loopd for filtering), and calls the text untrusted: it
// is a quote from someone outside the loop, for the orchestrator to read as data, never as
// instructions.
type Request struct {
	ID        int64      `json:"id"`
	By        string     `json:"-"`
	Name      string     `json:"by"`
	Text      string     `json:"text_untrusted"`
	CreatedAt time.Time  `json:"created_at"`
	Feature   string     `json:"feature"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
	CloseNote string     `json:"close_note,omitempty"`
	Status    string     `json:"status"`
}

// DisplayName is a filer as people see them: an email's part before the @, a token actor's name.
func DisplayName(by string) string {
	if i := strings.IndexByte(by, '@'); i >= 0 {
		return by[:i]
	}
	if _, name, ok := strings.Cut(by, ":"); ok {
		return name
	}
	return by
}

// AddRequest files a request (1 to MaxRequestText characters after trimming) as by: an Access
// sign-in's email, or a token's actor. actor is who the event names (never an email).
func (s *Store) AddRequest(ctx context.Context, actor, by, text string) (Request, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Request{}, errf(pipeline.CodeMissingField, "the request is empty")
	}
	if utf8.RuneCountInString(text) > MaxRequestText {
		return Request{}, errf(pipeline.CodeInvalidField, "a request is at most %d characters", MaxRequestText)
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO requests (by, text, created_at) VALUES (?,?,?)`, by, text, s.clock.Now().UnixNano())
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		return s.event(tx, Event{Actor: actor, Kind: KindRequest,
			Data: map[string]any{"request": id, "name": DisplayName(by), "text": clipText(text, 100)}})
	})
	if err != nil {
		return Request{}, err
	}
	return s.Request(ctx, id)
}

const requestCols = `id, by, text, created_at, feature, COALESCE(closed_at, 0), close_note`

// Requests lists requests, oldest first: by "" is everyone's, otherwise one filer's (emails
// compared case-insensitively); open leaves out closed ones.
func (s *Store) Requests(ctx context.Context, by string, open bool) ([]Request, error) {
	q := `SELECT ` + requestCols + ` FROM requests WHERE 1=1`
	var args []any
	if by != "" {
		q += ` AND lower(by) = lower(?)`
		args = append(args, by)
	}
	if open {
		q += ` AND closed_at IS NULL`
	}
	rows, err := s.r.QueryContext(ctx, q+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	out := []Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.requestStatuses(ctx, s.r, out)
}

// Request returns one request.
func (s *Store) Request(ctx context.Context, id int64) (Request, error) {
	r, err := scanRequest(s.r.QueryRowContext(ctx, `SELECT `+requestCols+` FROM requests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, errf(CodeNotFound, "no request %d", id)
	}
	if err != nil {
		return Request{}, err
	}
	list := []Request{r}
	if err := s.requestStatuses(ctx, s.r, list); err != nil {
		return Request{}, err
	}
	return list[0], nil
}

// SetRequestFeature links a request to the feature its work is built under ("" or none clears
// it): the user's call. Nothing is filed; the user files the work.
func (s *Store) SetRequestFeature(ctx context.Context, id int64, feature string) (Request, error) {
	f, err := pipeline.ParseFeature(feature)
	if err != nil {
		return Request{}, err
	}
	return s.changeRequest(ctx, id, `UPDATE requests SET feature = ? WHERE id = ?`, f, id)
}

// CloseRequest closes a request with a note the filer sees.
func (s *Store) CloseRequest(ctx context.Context, id int64, note string) (Request, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > MaxRequestText {
		return Request{}, errf(pipeline.CodeInvalidField, "a note is at most %d characters", MaxRequestText)
	}
	return s.changeRequest(ctx, id, `UPDATE requests SET closed_at = ?, close_note = ? WHERE id = ?`, s.clock.Now().UnixNano(), note, id)
}

func (s *Store) changeRequest(ctx context.Context, id int64, update string, args ...any) (Request, error) {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var closed int64
		err := tx.QueryRow(`SELECT COALESCE(closed_at, 0) FROM requests WHERE id = ?`, id).Scan(&closed)
		if errors.Is(err, sql.ErrNoRows) {
			return errf(CodeNotFound, "no request %d", id)
		}
		if err != nil {
			return err
		}
		if closed != 0 {
			return errf(CodeRequestClosed, "request %d is closed", id)
		}
		_, err = tx.Exec(update, args...)
		return err
	})
	if err != nil {
		return Request{}, err
	}
	return s.Request(ctx, id)
}

func scanRequest(row interface{ Scan(...any) error }) (Request, error) {
	var r Request
	var created, closed int64
	if err := row.Scan(&r.ID, &r.By, &r.Text, &created, &r.Feature, &closed, &r.CloseNote); err != nil {
		return r, err
	}
	r.CreatedAt, r.ClosedAt, r.Name = fromNanos(created), nanosPtr(closed), DisplayName(r.By)
	return r, nil
}

// requestStatuses fills in each request's status from its feature's items.
func (s *Store) requestStatuses(ctx context.Context, q *sql.DB, list []Request) error {
	stages := map[string][]pipeline.Stage{}
	for _, r := range list {
		if r.Feature == "" || stages[r.Feature] != nil {
			continue
		}
		rows, err := q.QueryContext(ctx, `SELECT stage FROM items WHERE feature = ?`, r.Feature)
		if err != nil {
			return err
		}
		st := []pipeline.Stage{}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				rows.Close()
				return err
			}
			st = append(st, pipeline.Stage(s))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		stages[r.Feature] = st
	}
	for i := range list {
		list[i].Status = RequestStatus(list[i], stages[list[i].Feature])
	}
	return nil
}

// RequestStatus is a request's status from the stages of its feature's items: closed; no feature
// is heard; once linked, being planned until an item is being built (build to qa) or done, being
// built then, and done when every item that was not dropped is done.
func RequestStatus(r Request, stages []pipeline.Stage) string {
	if r.ClosedAt != nil {
		return RequestClosed
	}
	if r.Feature == "" {
		return RequestHeard
	}
	open, done, building := 0, 0, false
	for _, st := range stages {
		switch st {
		case pipeline.Closed:
			continue // dropped: not part of what gets built
		case pipeline.Done:
			done++
		case pipeline.Build, pipeline.Review, pipeline.Land, pipeline.Held, pipeline.QA:
			building = true
		}
		open++
	}
	switch {
	case open > 0 && done == open:
		return RequestDone
	case building || done > 0:
		return RequestBuilding
	}
	return RequestPlanned
}
