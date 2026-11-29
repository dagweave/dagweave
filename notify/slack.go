// Package notify holds the out-of-band alerting transports (Slack today) that sit
// alongside the mailer. Like the mailer it is a dumb transport: the caller composes
// the message text; this package only POSTs it to a configured endpoint.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// SlackNotifier POSTs a message to a Slack incoming-webhook URL. The HTTP client
// is injectable so tests point it at a fake server (never live Slack); a nil
// client falls back to http.DefaultClient.
type SlackNotifier struct {
	HTTP *http.Client
}

// Send posts {"text": text} to the given incoming-webhook URL. A blank URL is a
// no-op (the team has not configured Slack). Slack's webhook replies 200 "ok" on
// success; any non-2xx is surfaced as an error for the caller to log.
func (n *SlackNotifier) Send(ctx context.Context, webhookURL, text string) error {
	if webhookURL == "" {
		return nil
	}
	payload, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := n.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("slack webhook: unexpected status %d", resp.StatusCode)
	}
	return nil
}
