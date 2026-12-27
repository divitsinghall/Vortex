// Package ws sends the live logs of a function from Redis to WebSocket clients.
package ws

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/vortex/vortex-api/internal/api"
	"github.com/vortex/vortex-api/internal/tracing"
)

type Handler struct {
	Redis    *redis.Client
	Upgrader websocket.Upgrader
	// tickets is nil when connections do not need a ticket
	tickets *ticketStore
}

// NewHandler creates the log stream handler. Only websites in allowedOrigins can connect from a browser.
func NewHandler(redisClient *redis.Client, allowedOrigins []string, requireTicket bool) *Handler {
	var tickets *ticketStore
	if requireTicket {
		tickets = newTicketStore()
	}
	return &Handler{
		tickets: tickets,
		Redis:   redisClient,
		Upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				origin := r.Header.Get("Origin")
				// Browsers always send an origin, so this is another kind of client
				if origin == "" {
					return true
				}
				return slices.Contains(allowedOrigins, origin)
			},
			ReadBufferSize:  1024,
			WriteBufferSize: 1024,
		},
	}
}

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/ws/{functionID}", h.HandleLogStream)
}

// RegisterTicketRoute registers the route that needs the API token.
func (h *Handler) RegisterTicketRoute(r chi.Router) {
	r.Post("/ws-ticket/{functionID}", h.HandleTicket)
}

// TicketResponse is the response body for POST /ws-ticket/{functionID}.
type TicketResponse struct {
	Ticket string `json:"ticket"` // empty when no ticket is needed
}

// HandleTicket handles POST /ws-ticket/{functionID}.
//
// Browsers cannot send a token with a WebSocket, so they send a ticket that
// works once, for one function, for 30 seconds.
func (h *Handler) HandleTicket(w http.ResponseWriter, r *http.Request) {
	functionID := chi.URLParam(r, "functionID")
	if !api.IsFunctionID(functionID) {
		api.WriteError(w, http.StatusBadRequest, "Invalid function ID", nil)
		return
	}
	tracing.SetFunctionID(r.Context(), functionID)
	if h.tickets == nil {
		api.WriteJSON(w, http.StatusOK, TicketResponse{})
		return
	}

	value, err := h.tickets.issue(functionID)
	if errors.Is(err, errTooManyTickets) {
		api.WriteError(w, http.StatusServiceUnavailable, "Too many log streams are being opened, try again later", err)
		return
	}
	if err != nil {
		api.WriteError(w, http.StatusInternalServerError, "Failed to create a ticket", err)
		return
	}
	api.WriteJSON(w, http.StatusOK, TicketResponse{Ticket: value})
}

// HandleLogStream handles GET /ws/{functionID}?ticket=...
//
// Redis Pub/Sub keeps no history, so a client that connects after the function has started
// misses the first lines. The response of the call always has all of them.
func (h *Handler) HandleLogStream(w http.ResponseWriter, r *http.Request) {
	functionID := chi.URLParam(r, "functionID")
	if !api.IsFunctionID(functionID) {
		api.WriteError(w, http.StatusBadRequest, "Invalid function ID", nil)
		return
	}
	if h.tickets != nil && !h.tickets.redeem(r.URL.Query().Get("ticket"), functionID) {
		api.WriteError(w, http.StatusUnauthorized, "Missing, used or expired ticket", nil)
		return
	}

	conn, err := h.Upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade failed for function %s: %v", functionID, err)
		return
	}
	defer conn.Close()

	log.Printf("WebSocket connected for function %s", functionID)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	channel := "logs:" + functionID
	pubsub := h.Redis.Subscribe(ctx, channel)
	defer func() {
		if err := pubsub.Close(); err != nil {
			log.Printf("Error closing Redis subscription for %s: %v", functionID, err)
		}
	}()

	// Reading is the only way to notice that the client has left
	go func() {
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				log.Printf("WebSocket disconnected for function %s: %v", functionID, err)
				cancel()
				return
			}
		}
	}()

	ch := pubsub.Channel()

	for {
		select {
		case <-ctx.Done():
			log.Printf("Context cancelled for function %s, closing stream", functionID)
			return
		case msg, ok := <-ch:
			if !ok {
				log.Printf("Redis channel closed for function %s", functionID)
				return
			}
			if err := conn.WriteMessage(websocket.TextMessage, []byte(msg.Payload)); err != nil {
				log.Printf("WebSocket write failed for function %s: %v", functionID, err)
				return
			}
		}
	}
}
