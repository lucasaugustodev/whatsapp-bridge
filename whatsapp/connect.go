package whatsapp

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/lucasaugustodev/whatsapp-bridge/cdp"
)

// cdpTarget represents a CDP target from /json endpoint.
type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// Connect scans CDP ports 9222-9400, finds WhatsApp Web, connects, and sets viewport.
func Connect() (*cdp.Connection, error) {
	client := &http.Client{Timeout: 2 * time.Second}

	for port := 9222; port <= 9400; port++ {
		endpoint := fmt.Sprintf("http://127.0.0.1:%d/json", port)
		resp, err := client.Get(endpoint)
		if err != nil {
			continue
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			continue
		}

		var targets []cdpTarget
		if err := json.Unmarshal(body, &targets); err != nil {
			continue
		}

		for _, t := range targets {
			if t.Type != "page" {
				continue
			}
			if !strings.Contains(strings.ToLower(t.URL), "whatsapp.com") {
				continue
			}
			if t.WebSocketDebuggerURL == "" {
				continue
			}

			log.Printf("Found WhatsApp on port %d: %s", port, t.Title)

			conn, err := cdp.Dial(t.WebSocketDebuggerURL)
			if err != nil {
				log.Printf("Failed to connect to WhatsApp on port %d: %v", port, err)
				continue
			}

			conn.PageTitle = t.Title
			conn.PageURL = t.URL

			// Set viewport
			if err := conn.SetViewport(1440, 900); err != nil {
				log.Printf("Warning: failed to set viewport: %v", err)
			}

			// Enable Runtime events for console message capture
			conn.Send("Runtime.enable", nil)
			conn.Send("Page.enable", nil)

			log.Printf("Connected to WhatsApp on port %d", port)
			return conn, nil
		}
	}

	return nil, fmt.Errorf("WhatsApp not found. Scanned ports 9222-9400. Make sure WhatsApp Web is open in a browser with --remote-debugging-port enabled")
}
