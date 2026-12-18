package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

type sseSubscriber struct {
	ch       chan []byte
	tenantID string
	isAdmin  bool
}

// SSEBroker manages real-time Server-Sent Event client subscriptions
type SSEBroker struct {
	clients map[chan []byte]*sseSubscriber
	mu      sync.RWMutex
}

// NewSSEBroker initializes a new SSE event broker
func NewSSEBroker() *SSEBroker {
	return &SSEBroker{
		clients: make(map[chan []byte]*sseSubscriber),
	}
}

// AddClient registers a new subscriber channel with admin access (backward compatible)
func (b *SSEBroker) AddClient() chan []byte {
	return b.AddClientWithTenant("", true)
}

// AddClientWithTenant registers a new subscriber channel with optional tenant isolation
func (b *SSEBroker) AddClientWithTenant(tenantID string, isAdmin bool) chan []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan []byte, 64)
	b.clients[ch] = &sseSubscriber{
		ch:       ch,
		tenantID: strings.TrimSpace(tenantID),
		isAdmin:  isAdmin,
	}
	return ch
}

// RemoveClient unregisters and closes a subscriber channel
func (b *SSEBroker) RemoveClient(ch chan []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.clients[ch]; ok {
		delete(b.clients, ch)
		close(ch)
	}
}

// BroadcastTenant dispatches an SSE event formatted message to authorized clients
func (b *SSEBroker) BroadcastTenant(tenantID, eventType string, data interface{}) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	msg := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, payload))

	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch, sub := range b.clients {
		allowed := false
		if sub.tenantID != "" {
			allowed = tenantID == "" || sub.tenantID == tenantID
		} else {
			allowed = tenantID == "" || sub.isAdmin
		}
		if allowed {
			select {
			case ch <- msg:
			default:
				// Buffer full, skip to prevent blocking
			}
		}
	}
}

// Broadcast dispatches an SSE event formatted message to all active clients (kept for backward compatibility)
func (b *SSEBroker) Broadcast(eventType string, data interface{}) {
	b.BroadcastTenant("", eventType, data)
}

// StreamTelemetry handles GET /api/v1/telemetry/stream
// Delivers zero-latency real-time server-sent events for telemetry, alarms, and downlink ACKs.
func (h *APIHandler) StreamTelemetry(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: valid session token required for real-time telemetry stream")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming unsupported by connection")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	if w.Header().Get("Access-Control-Allow-Origin") == "" {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}

	requestedTenant := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if requestedTenant == "" {
		requestedTenant = caller.TenantID
	}
	if caller.Role != "admin" && requestedTenant != "" && !h.userOwnsTenant(caller, requestedTenant) {
		writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to subscribe to this workspace stream")
		return
	}

	clientCh := h.sseBroker.AddClientWithTenant(requestedTenant, caller.Role == "admin")
	defer h.sseBroker.RemoveClient(clientCh)

	// Send initial connection handshake
	initPayload, _ := json.Marshal(map[string]interface{}{
		"status":  "connected",
		"message": "Real-time SSE telemetry stream established",
		"time":    time.Now().UTC(),
	})
	_, _ = fmt.Fprintf(w, "event: connected\ndata: %s\n\n", initPayload)
	flusher.Flush()

	ctx := r.Context()
	ticker := time.NewTicker(15 * time.Second) // Keepalive heartbeat
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Send comment heartbeat to keep HTTP connections alive across proxies
			_, err := fmt.Fprintf(w, ": heartbeat %s\n\n", time.Now().UTC().Format(time.RFC3339))
			if err != nil {
				return
			}
			flusher.Flush()
		case msg, ok := <-clientCh:
			if !ok {
				return
			}
			_, err := w.Write(msg)
			if err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
