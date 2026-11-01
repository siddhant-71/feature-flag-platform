// Package alert tells the team when the platform rolls something back.
// It always logs; if ALERT_WEBHOOK_URL is set it also POSTs JSON there
// (works with Slack/Discord/Teams incoming webhooks via a small adapter).
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"
)

type Alert struct {
	Title       string    `json:"title"`
	FlagKey     string    `json:"flag_key"`
	Environment string    `json:"environment"`
	Reason      string    `json:"reason"`
	Details     any       `json:"details,omitempty"`
	At          time.Time `json:"at"`
}

type Notifier struct {
	URL    string
	client *http.Client
}

func New(url string) *Notifier {
	return &Notifier{URL: url, client: &http.Client{Timeout: 5 * time.Second}}
}

// Send never blocks the caller; delivery happens in the background.
func (n *Notifier) Send(a Alert) {
	a.At = time.Now().UTC()
	slog.Warn("ALERT: "+a.Title, "flag", a.FlagKey, "env", a.Environment, "reason", a.Reason)
	if n.URL == "" {
		return
	}
	go func() {
		body, _ := json.Marshal(a)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := n.client.Do(req)
		if err != nil {
			slog.Error("alert webhook failed", "err", err)
			return
		}
		resp.Body.Close()
	}()
}
