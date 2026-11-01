package main

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
)

var (
	promConns = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "ff_stream_connections", Help: "Open SSE connections on this stream server.",
	})
	promSent = promauto.NewCounter(prometheus.CounterOpts{
		Name: "ff_stream_events_sent_total", Help: "Flag events written to SSE clients.",
	})
	promSlow = promauto.NewCounter(prometheus.CounterOpts{
		Name: "ff_stream_slow_clients_dropped_total", Help: "Clients disconnected for not keeping up.",
	})
)

// client is one open SSE connection. Each has a small buffer; a client that
// can't keep up is disconnected (it will reconnect and catch up by version)
// rather than slowing everyone else down.
type client struct {
	env    string
	events chan flags.Flag
	kicked chan struct{}
	once   sync.Once
}

func (c *client) kick() { c.once.Do(func() { close(c.kicked) }) }

// hub fans each change out to the clients of that environment.
type hub struct {
	mu      sync.RWMutex
	clients map[string]map[*client]struct{}
}

func newHub() *hub { return &hub{clients: map[string]map[*client]struct{}{}} }

func (h *hub) add(env string) *client {
	c := &client{env: env, events: make(chan flags.Flag, 16), kicked: make(chan struct{})}
	h.mu.Lock()
	if h.clients[env] == nil {
		h.clients[env] = map[*client]struct{}{}
	}
	h.clients[env][c] = struct{}{}
	h.mu.Unlock()
	promConns.Inc()
	return c
}

func (h *hub) remove(c *client) {
	h.mu.Lock()
	if _, ok := h.clients[c.env][c]; ok {
		delete(h.clients[c.env], c)
		promConns.Dec()
	}
	h.mu.Unlock()
}

func (h *hub) broadcast(f flags.Flag) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients[f.Environment] {
		select {
		case c.events <- f:
		default:
			promSlow.Inc()
			c.kick()
		}
	}
}
