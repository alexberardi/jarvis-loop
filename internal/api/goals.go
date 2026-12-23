package api

import (
	"net/http"
	"strconv"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Goals (store/goals.go): anyone who reads the board reads them; every change is the user's
// token's alone (the routes below, and store/goalauth.go again in the store). Approving, editing
// and removing by number name the list the user saw (sha256, at least pipeline.ShortSHA of it).

func (s *server) listGoals(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.Goals(r.Context(), r.URL.Query().Get("all") != "1")
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) getGoal(w http.ResponseWriter, r *http.Request) {
	g, err := s.st.Goal(r.Context(), r.PathValue("feature"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *server) approveGoal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SHA256 string `json:"sha256"`
		Manual []int  `json:"manual"`
	}
	if !decode(w, r, &body) {
		return
	}
	g, err := s.st.ApproveGoal(r.Context(), PrincipalFrom(r.Context()).Actor(), r.PathValue("feature"), body.SHA256, body.Manual)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *server) addScenario(w http.ResponseWriter, r *http.Request) {
	var sc pipeline.Scenario
	if !decode(w, r, &sc) {
		return
	}
	g, err := s.st.AddScenario(r.Context(), PrincipalFrom(r.Context()).Actor(), r.PathValue("feature"), sc)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func scenarioN(w http.ResponseWriter, r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n <= 0 {
		badRequest(w, "a scenario's number is a positive number")
		return 0, false
	}
	return n, true
}

func (s *server) editScenario(w http.ResponseWriter, r *http.Request) {
	n, ok := scenarioN(w, r)
	if !ok {
		return
	}
	var body struct {
		pipeline.ScenarioEdit
		SHA256 string `json:"sha256"`
	}
	if !decode(w, r, &body) {
		return
	}
	g, err := s.st.EditScenario(r.Context(), PrincipalFrom(r.Context()).Actor(), r.PathValue("feature"), body.SHA256, n, body.ScenarioEdit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *server) removeScenario(w http.ResponseWriter, r *http.Request) {
	n, ok := scenarioN(w, r)
	if !ok {
		return
	}
	g, err := s.st.RemoveScenario(r.Context(), PrincipalFrom(r.Context()).Actor(), r.PathValue("feature"), r.URL.Query().Get("sha256"), n)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *server) dropGoal(w http.ResponseWriter, r *http.Request) {
	g, err := s.st.DropGoal(r.Context(), PrincipalFrom(r.Context()).Actor(), r.PathValue("feature"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}
