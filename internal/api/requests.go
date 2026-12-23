package api

import "net/http"

// Requests (store/requests.go): people file them on the site; these are the user's and the
// orchestrator's view of them, and the user's way to settle one. Nothing here files an item.

// listRequests is the open requests, or every one with ?all=1.
func (s *server) listRequests(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.Requests(r.Context(), "", r.URL.Query().Get("all") != "1")
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// addRequest files a request as the token's principal (the site's form is the usual way).
func (s *server) addRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &body) {
		return
	}
	actor := PrincipalFrom(r.Context()).Actor()
	req, err := s.st.AddRequest(r.Context(), actor, actor, body.Text)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, req)
}

// requestFeature links a request to a feature (store.SetRequestFeature).
func (s *server) requestFeature(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Feature string `json:"feature"`
	}
	if !decode(w, r, &body) {
		return
	}
	req, err := s.st.SetRequestFeature(r.Context(), id, body.Feature)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

// closeRequest closes a request with a note for the person who filed it.
func (s *server) closeRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if !decode(w, r, &body) {
		return
	}
	req, err := s.st.CloseRequest(r.Context(), id, body.Note)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}
