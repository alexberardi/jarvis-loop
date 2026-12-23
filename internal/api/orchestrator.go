package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/slack"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// The orchestrator's routes (docs/phases/08-orchestrator.md, "What it may do"). How it acts for the
// user is in onbehalf.go.

func actor(r *http.Request) string { return PrincipalFrom(r.Context()).Actor() }

func (s *server) orchAnswer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Kind   string `json:"kind"`
		Text   string `json:"text"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchAnswer(r.Context(), actor(r), id, body.Kind, body.Text, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchRetry(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
		// NotOn is a runner the next claim skips; ParkMinutes holds the item before its next claim.
		NotOn       string `json:"not_on"`
		ParkMinutes int    `json:"park_minutes"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchRetryWith(r.Context(), actor(r), id, body.Reason,
		store.RetryOptions{NotOn: body.NotOn, Park: time.Duration(body.ParkMinutes) * time.Minute})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchPriority(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Priority string `json:"priority"`
		Reason   string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchPriority(r.Context(), actor(r), id, body.Priority, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchLink(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		After  int64  `json:"after"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchLink(r.Context(), actor(r), id, body.After, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchWait(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body waitBody
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchWait(r.Context(), actor(r), id, body.On, body.PRs, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

// The self-unstick fixes (#25): each is checked in the store (pipeline/unstick.go).

func (s *server) orchResources(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Resources []string `json:"resources"`
		Reason    string   `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchResources(r.Context(), actor(r), id, body.Resources, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchKeep(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		After  int64  `json:"after"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchKeep(r.Context(), actor(r), id, body.After, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchRetryQA(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		After  int64  `json:"after"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchRetryQA(r.Context(), actor(r), id, body.After, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchRebuild(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Cause  string `json:"cause"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchRebuild(r.Context(), actor(r), id, body.Cause, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

// orchProof is the proof sweep's action: the proof of a qa item that has none
// (docs/decisions/2026-10-18-qa-proofs.md).
func (s *server) orchProof(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Checks json.RawMessage `json:"checks"`
		Reason string          `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := s.st.OrchProof(r.Context(), actor(r), id, body.Checks, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *server) orchAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		store.NewItem
		Signature string `json:"signature"`
		Reason    string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, dup, err := s.st.OrchAdd(r.Context(), actor(r), body.NewItem, body.Signature, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	status := http.StatusCreated
	if dup {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"item": it, "duplicate": dup})
}

func (s *server) orchEscalate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ItemID         int64  `json:"item_id"`
		Text           string `json:"text"`
		Recommendation string `json:"recommendation"`
		Reason         string `json:"reason"`
		// Class is the night class the night shift may act on (pipeline.EscalationClasses);
		// Deferred is what a scope choice leaves for a P3 item.
		Class    string `json:"class"`
		Deferred string `json:"deferred"`
		// Step is a hand step the user must do before the recommendation can be the answer:
		// Accept then holds the item until they confirm it, and the night shift never acts.
		Step string `json:"step"`
		// StepAction is a step the loop does itself on Accept (resources, link, add), in one press.
		StepAction *store.StepAction `json:"step_action"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.ItemID < 0 {
		badRequest(w, "item_id must be a positive number, or 0 for none")
		return
	}
	ev, err := s.st.OrchEscalateStep(r.Context(), actor(r), body.ItemID, body.Text, body.Recommendation, body.Reason, body.Class, body.Deferred, body.Step, body.StepAction)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

func (s *server) orchAgents(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ActiveAgents *int   `json:"active_agents"`
		Reason       string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.ActiveAgents == nil {
		s.fail(w, &pipeline.Error{Code: pipeline.CodeMissingField, Message: "active_agents is required"})
		return
	}
	c, err := s.st.OrchAgentsDown(r.Context(), actor(r), *body.ActiveAgents, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *server) orchNote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text   string `json:"text"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	ev, err := s.st.OrchNote(r.Context(), actor(r), body.Text, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

func (s *server) orchNotebook(w http.ResponseWriter, r *http.Request) {
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			badRequest(w, "limit must be a number")
			return
		}
		limit = n
	}
	notes, err := s.st.Notebook(r.Context(), limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": notes})
}

// orchMessages lists the messages to the orchestrator (mentions and DMs) after event id since, at
// most limit (default and cap 200): what triggers its turns (piece 3).
func (s *server) orchMessages(w http.ResponseWriter, r *http.Request) {
	var since int64
	limit := 200
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			badRequest(w, "since must be an event id")
			return
		}
		since = n
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			badRequest(w, "limit must be a positive number")
			return
		}
		limit = min(n, 200)
	}
	msgs, err := s.st.OrchMessages(r.Context(), since, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

// replyChannel is where the orchestrator may answer: the loop's channels and DMs with it.
func replyChannel(c string) bool {
	return c == slack.ChannelLoop || c == slack.ChannelDigest || c == slack.ChannelPlan || slack.IsDM(c)
}

func (s *server) orchReply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Channel  string `json:"channel"`
		ThreadTS string `json:"thread_ts"`
		Text     string `json:"text"`
		Reason   string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Channel != "" && !replyChannel(body.Channel) {
		badRequest(w, "channel must be #loop, #loop-digest, #plan or a DM with the orchestrator")
		return
	}
	ev, err := s.st.OrchReply(r.Context(), actor(r), body.Channel, body.ThreadTS, body.Text, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

func (s *server) orchAskApproval(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if !decode(w, r, &body) {
		return
	}
	ev, err := s.st.OrchAskApproval(r.Context(), actor(r), id, body.Reason)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

// orchSnapshot is what an orchestrate turn sees (store.OrchSnapshot).
func (s *server) orchSnapshot(w http.ResponseWriter, r *http.Request) {
	snap, err := s.st.OrchSnapshot(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// orchTurnResult is a runner finishing the orchestrate turn it holds.
func (s *server) orchTurnResult(w http.ResponseWriter, r *http.Request) {
	turn, err := strconv.ParseInt(r.PathValue("turn"), 10, 64)
	if err != nil || turn <= 0 {
		badRequest(w, "turn must be a positive number")
		return
	}
	var body store.OrchTurnResult
	if !decode(w, r, &body) {
		return
	}
	t, err := s.st.OrchestrateResult(r.Context(), PrincipalFrom(r.Context()).Name, turn, body)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"turn": t})
}
