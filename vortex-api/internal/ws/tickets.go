package ws

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

const (
	ticketLifetime = 30 * time.Second
	maxTickets     = 1000
)

var errTooManyTickets = errors.New("too many unused tickets")

type ticket struct {
	functionID string
	expires    time.Time
}

// ticketStore holds the tickets that were given out and not used yet.
// They are kept in memory, so this works with one API server only.
type ticketStore struct {
	mu      sync.Mutex
	tickets map[string]ticket
	now     func() time.Time // replaced in tests
}

func newTicketStore() *ticketStore {
	return &ticketStore{tickets: make(map[string]ticket), now: time.Now}
}

// issue returns a new random ticket for one function.
func (s *ticketStore) issue(functionID string) (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	value := hex.EncodeToString(random)

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	for key, t := range s.tickets {
		if !now.Before(t.expires) {
			delete(s.tickets, key)
		}
	}
	if len(s.tickets) >= maxTickets {
		return "", errTooManyTickets
	}

	s.tickets[value] = ticket{functionID: functionID, expires: now.Add(ticketLifetime)}
	return value, nil
}

// redeem uses up a ticket and reports whether it was valid for the function.
func (s *ticketStore) redeem(value, functionID string) bool {
	// The lookup and the delete share one lock, so two connections cannot use one ticket
	s.mu.Lock()
	defer s.mu.Unlock()

	t, found := s.tickets[value]
	if !found {
		return false
	}
	delete(s.tickets, value)
	return t.functionID == functionID && s.now().Before(t.expires)
}
