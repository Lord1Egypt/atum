package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/Lord1Egypt/atum/internal/experiment"
	"github.com/Lord1Egypt/atum/internal/prompts"
)

// SetExperimentManager enables the experiment endpoints.
func (s *Server) SetExperimentManager(m *experiment.Manager) { s.experiments = m }

// Experiments returns the experiment manager, if configured.
func (s *Server) Experiments() *experiment.Manager { return s.experiments }

func (s *Server) routeExperiments(r chi.Router) {
	r.Get("/personas", s.personasList)
	r.Get("/experiments", s.expList)
	r.Post("/experiments", s.expCreate)
	r.Get("/experiments/{id}", s.expGet)
	r.Get("/experiments/{id}/events", s.expEvents)
	r.Post("/experiments/{id}/start", s.expAction((*experiment.Manager).Start))
	r.Post("/experiments/{id}/resume", s.expAction((*experiment.Manager).Start))
	r.Post("/experiments/{id}/pause", s.expAction((*experiment.Manager).Pause))
	r.Post("/experiments/{id}/stop", s.expAction((*experiment.Manager).Stop))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func expError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, experiment.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, experiment.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, experiment.ErrTransition), errors.Is(err, experiment.ErrCapacity):
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (s *Server) expManager(w http.ResponseWriter) *experiment.Manager {
	if s.experiments == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "experiments are not enabled"})
	}
	return s.experiments
}

func (s *Server) expList(w http.ResponseWriter, r *http.Request) {
	m := s.expManager(w)
	if m == nil {
		return
	}
	list, err := m.List()
	if err != nil {
		expError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) expCreate(w http.ResponseWriter, r *http.Request) {
	m := s.expManager(w)
	if m == nil {
		return
	}
	var spec experiment.Spec
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body: " + err.Error()})
		return
	}
	e, err := m.Create(spec)
	if err != nil {
		expError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (s *Server) expGet(w http.ResponseWriter, r *http.Request) {
	m := s.expManager(w)
	if m == nil {
		return
	}
	e, err := m.Get(chi.URLParam(r, "id"))
	if err != nil {
		expError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) expEvents(w http.ResponseWriter, r *http.Request) {
	m := s.expManager(w)
	if m == nil {
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := m.Get(id); err != nil {
		expError(w, err)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := m.Events(id, after, limit)
	if err != nil {
		expError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) expAction(fn func(*experiment.Manager, string) (experiment.Experiment, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m := s.expManager(w)
		if m == nil {
			return
		}
		e, err := fn(m, chi.URLParam(r, "id"))
		if err != nil {
			expError(w, err)
			return
		}
		if s.audit != nil {
			if err := s.audit.Log("operator", "experiment."+string(e.Status), map[string]any{"experiment_id": e.ID}, ""); err != nil {
				log.Printf("audit log write failed for experiment %s: %v", e.ID, err)
			}
		}
		writeJSON(w, http.StatusOK, e)
	}
}

// writeError writes {"error": msg} with proper JSON encoding, so user input
// or error text can never break or inject into the response document.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// personasList returns the reviewed persona prompts with their versions, for
// read-only inspection.
func (s *Server) personasList(w http.ResponseWriter, r *http.Request) {
	out := []prompts.Persona{}
	for _, n := range prompts.Names() {
		p, err := prompts.Resolve(n)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, p)
	}
	writeJSON(w, http.StatusOK, out)
}
