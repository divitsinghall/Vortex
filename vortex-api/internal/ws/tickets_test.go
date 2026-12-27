package ws

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	functionA = "a1b2c3d4-e5f6-4890-abcd-ef1234567890"
	functionB = "00000000-0000-4000-8000-000000000000"
)

func mustIssue(t *testing.T, s *ticketStore, functionID string) string {
	t.Helper()
	value, err := s.issue(functionID)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestTicketWorksOnce(t *testing.T) {
	s := newTicketStore()
	value := mustIssue(t, s, functionA)
	if len(value) != 64 {
		t.Fatalf("ticket has %d characters, want 64", len(value))
	}
	if !s.redeem(value, functionA) {
		t.Fatal("a new ticket was refused")
	}
	if s.redeem(value, functionA) {
		t.Fatal("a used ticket was accepted")
	}
}

func TestTicketIsForOneFunction(t *testing.T) {
	s := newTicketStore()
	value := mustIssue(t, s, functionA)
	if s.redeem(value, functionB) {
		t.Fatal("a ticket for another function was accepted")
	}
	if s.redeem(value, functionA) {
		t.Fatal("the ticket was still valid after a wrong use")
	}
}

func TestTicketExpires(t *testing.T) {
	tests := []struct {
		name  string
		age   time.Duration
		valid bool
	}{
		{"just before", ticketLifetime - time.Millisecond, true},
		{"at the limit", ticketLifetime, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			s := newTicketStore()
			s.now = func() time.Time { return now }
			value := mustIssue(t, s, functionA)
			now = now.Add(tt.age)
			if s.redeem(value, functionA) != tt.valid {
				t.Fatalf("valid is %v after %v, want %v", !tt.valid, tt.age, tt.valid)
			}
		})
	}
}

func TestParallelConnectionsCannotShareATicket(t *testing.T) {
	s := newTicketStore()
	for round := 0; round < 200; round++ {
		value := mustIssue(t, s, functionA)
		var accepted atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if s.redeem(value, functionA) {
					accepted.Add(1)
				}
			}()
		}
		wg.Wait()
		if accepted.Load() != 1 {
			t.Fatalf("%d connections used one ticket", accepted.Load())
		}
	}
}

func TestTicketsAreCappedAndExpiredOnesRemoved(t *testing.T) {
	now := time.Now()
	s := newTicketStore()
	s.now = func() time.Time { return now }
	for i := 0; i < maxTickets; i++ {
		mustIssue(t, s, functionA)
	}
	if _, err := s.issue(functionA); !errors.Is(err, errTooManyTickets) {
		t.Fatalf("error is %v, want errTooManyTickets", err)
	}

	now = now.Add(ticketLifetime)
	mustIssue(t, s, functionA)
	if len(s.tickets) != 1 {
		t.Fatalf("%d tickets are stored, want only the new one", len(s.tickets))
	}
}
