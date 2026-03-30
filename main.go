package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"

	"github.com/lucasaugustodev/whatsapp-bridge/cdp"
	"github.com/lucasaugustodev/whatsapp-bridge/mcp"
	"github.com/lucasaugustodev/whatsapp-bridge/whatsapp"
)

var conn *cdp.Connection

func main() {
	log.SetOutput(os.Stderr)
	log.SetPrefix("[whatsapp-bridge] ")

	// Auto-connect to WhatsApp on startup
	var err error
	conn, err = whatsapp.Connect()
	if err != nil {
		log.Printf("Warning: %v", err)
		log.Printf("Tools will return error until WhatsApp is available")
	} else {
		// Inject message observer
		if err := whatsapp.InjectMessageObserver(conn); err != nil {
			log.Printf("Warning: failed to inject observer: %v", err)
		}
	}

	server := mcp.NewServer()
	registerTools(server)
	server.Run()
}

func ensureConnected() error {
	if conn != nil && !conn.IsClosed() {
		return nil
	}
	var err error
	conn, err = whatsapp.Connect()
	if err != nil {
		return fmt.Errorf("WhatsApp not connected. Make sure WhatsApp Web is open in a browser with CDP enabled (--remote-debugging-port). Error: %v", err)
	}
	if err := whatsapp.InjectMessageObserver(conn); err != nil {
		log.Printf("Warning: failed to inject observer on reconnect: %v", err)
	}
	return nil
}

func registerTools(server *mcp.Server) {
	// 1. whatsapp_listen
	server.RegisterTool(mcp.Tool{
		Name:        "whatsapp_listen",
		Description: "Wait for a new WhatsApp message. Blocks until a message arrives or timeout. Use this in a loop to continuously monitor messages.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"timeout": map[string]interface{}{
					"type":        "integer",
					"description": "Timeout in seconds (default 300 = 5 min)",
				},
				"contact": map[string]interface{}{
					"type":        "string",
					"description": "Only listen for messages from this contact (optional, empty = all)",
				},
			},
		},
	}, func(args map[string]interface{}) mcp.ToolResult {
		if err := ensureConnected(); err != nil {
			return mcp.ErrorResult(err.Error())
		}

		timeout := 300
		if t, ok := args["timeout"].(float64); ok {
			timeout = int(t)
		}
		contact := ""
		if c, ok := args["contact"].(string); ok {
			contact = c
		}

		msg, err := whatsapp.WaitForMessage(conn, timeout, contact)
		if err != nil {
			return mcp.ErrorResult(err.Error())
		}

		data, _ := json.Marshal(msg)
		return mcp.TextResult(string(data))
	})

	// 2. whatsapp_send
	server.RegisterTool(mcp.Tool{
		Name:        "whatsapp_send",
		Description: "Send a WhatsApp message to a contact. Opens the chat, types the message, and presses Enter.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"contact": map[string]interface{}{
					"type":        "string",
					"description": "Contact name to send to",
				},
				"text": map[string]interface{}{
					"type":        "string",
					"description": "Message text to send",
				},
			},
			"required": []string{"contact", "text"},
		},
	}, func(args map[string]interface{}) mcp.ToolResult {
		if err := ensureConnected(); err != nil {
			return mcp.ErrorResult(err.Error())
		}

		contact, _ := args["contact"].(string)
		text, _ := args["text"].(string)
		if contact == "" || text == "" {
			return mcp.ErrorResult("Both 'contact' and 'text' are required")
		}

		if err := whatsapp.SendMessage(conn, contact, text); err != nil {
			return mcp.ErrorResult(fmt.Sprintf("Failed to send message: %v", err))
		}

		return mcp.TextResult(fmt.Sprintf("Message sent to %s: %s", contact, text))
	})

	// 3. whatsapp_check
	server.RegisterTool(mcp.Tool{
		Name:        "whatsapp_check",
		Description: "Check for new WhatsApp messages without blocking. Returns any messages received since last check.",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	}, func(args map[string]interface{}) mcp.ToolResult {
		if err := ensureConnected(); err != nil {
			return mcp.ErrorResult(err.Error())
		}

		msgs := whatsapp.GetPendingMessages(conn)
		if len(msgs) == 0 {
			return mcp.TextResult("No new messages")
		}

		data, _ := json.Marshal(msgs)
		return mcp.TextResult(string(data))
	})

	// 4. whatsapp_search
	server.RegisterTool(mcp.Tool{
		Name:        "whatsapp_search",
		Description: "Search for a WhatsApp contact by name. Returns matching contacts with their last message preview.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Contact name to search for",
				},
			},
			"required": []string{"name"},
		},
	}, func(args map[string]interface{}) mcp.ToolResult {
		if err := ensureConnected(); err != nil {
			return mcp.ErrorResult(err.Error())
		}

		name, _ := args["name"].(string)
		if name == "" {
			return mcp.ErrorResult("'name' is required")
		}

		contacts, err := whatsapp.SearchContact(conn, name)
		if err != nil {
			return mcp.ErrorResult(fmt.Sprintf("Search failed: %v", err))
		}

		if len(contacts) == 0 {
			return mcp.TextResult(fmt.Sprintf("No contacts found matching '%s'", name))
		}

		data, _ := json.Marshal(contacts)
		return mcp.TextResult(string(data))
	})

	// 5. whatsapp_screenshot
	server.RegisterTool(mcp.Tool{
		Name:        "whatsapp_screenshot",
		Description: "Take a screenshot of the current WhatsApp screen. Useful to see what's visible.",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	}, func(args map[string]interface{}) mcp.ToolResult {
		if err := ensureConnected(); err != nil {
			return mcp.ErrorResult(err.Error())
		}

		base64Data, err := conn.CaptureScreenshotBase64()
		if err != nil {
			return mcp.ErrorResult(fmt.Sprintf("Screenshot failed: %v", err))
		}

		return mcp.ImageResult(base64Data, "image/jpeg")
	})
}
