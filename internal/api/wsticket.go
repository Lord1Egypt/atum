package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// WebSocket tickets keep the long-lived operator token out of URLs: a
// client authenticated with the bearer header obtains a random ticket that
// is valid once, for a short time, and is the only credential accepted in
// the /ws query string.
const (
	wsTicketTTL        = 30 * time.Second
	maxOutstandingTkts = 256
)

type ticketStore struct {
	mu      sync.Mutex
	tickets map[string]time.Time
	now     func() time.Time
}

func newTicketStore() *ticketStore {
	return &ticketStore{tickets: map[string]time.Time{}, now: time.Now}
}

func (s *ticketStore) issue() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	t := hex.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, exp := range s.tickets {
		if now.After(exp) {
			delete(s.tickets, k)
		}
	}
	if len(s.tickets) >= maxOutstandingTkts {
		return "", errTooManyTickets
	}
	s.tickets[t] = now.Add(wsTicketTTL)
	return t, nil
}

// redeem consumes a ticket; it succeeds at most once and only before expiry.
func (s *ticketStore) redeem(t string) bool {
	if t == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.tickets[t]
	delete(s.tickets, t)
	return ok && !s.now().After(exp)
}

type ticketError string

func (e ticketError) Error() string { return string(e) }

const errTooManyTickets = ticketError("too many outstanding WebSocket tickets")

func (s *ticketStore) handleIssue(w http.ResponseWriter, r *http.Request) {
	t, err := s.issue()
	if err != nil {
		writeError(w, http.StatusTooManyRequests, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"ticket": t, "expires_in": int(wsTicketTTL / time.Second)})
}
