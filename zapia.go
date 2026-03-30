// +build ignore

// zapia.go — Standalone Zapia daemon
// Monitors WhatsApp via CDP, when "zapia" is mentioned,
// sends the command to Claude Code via `claude -p --resume`
// and sends the response back on WhatsApp.
//
// Usage: go run zapia.go [--session SESSION_ID]
// Or build: go build -o zapia.exe zapia.go

package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/lucasaugustodev/whatsapp-bridge/whatsapp"
)

func main() {
	log.SetPrefix("[zapia] ")
	log.SetFlags(log.LstdFlags)

	// Get or create session ID
	sessionID := ""
	for i, arg := range os.Args {
		if arg == "--session" && i+1 < len(os.Args) {
			sessionID = os.Args[i+1]
		}
	}

	// If no session, create one
	if sessionID == "" {
		log.Println("Creating new Claude Code session...")
		sid, err := createSession()
		if err != nil {
			log.Fatalf("Failed to create session: %v", err)
		}
		sessionID = sid
		log.Printf("Session created: %s", sessionID)
	} else {
		log.Printf("Using existing session: %s", sessionID)
	}

	// Connect to WhatsApp
	log.Println("Connecting to WhatsApp via CDP...")
	conn, err := whatsapp.Connect()
	if err != nil {
		log.Fatalf("Failed to connect to WhatsApp: %v", err)
	}
	log.Println("WhatsApp connected!")

	// Inject message observer
	if err := whatsapp.InjectMessageObserver(conn); err != nil {
		log.Printf("Warning: observer injection failed: %v", err)
	}

	log.Println("Zapia ativo! Monitorando WhatsApp...")
	log.Printf("Session: %s", sessionID)
	log.Println("Mande 'zapia <comando>' no WhatsApp para executar.")

	// Main loop
	for {
		msg, err := whatsapp.WaitForMessage(conn, 300, "") // 5 min timeout, all contacts
		if err != nil {
			if strings.Contains(err.Error(), "timeout") {
				continue // normal timeout, keep looping
			}
			log.Printf("Listen error: %v, reconnecting...", err)
			conn, err = whatsapp.Connect()
			if err != nil {
				log.Printf("Reconnect failed: %v, retrying in 10s...", err)
				time.Sleep(10 * time.Second)
				continue
			}
			whatsapp.InjectMessageObserver(conn)
			continue
		}

		log.Printf("Message from %s: %s", msg.From, msg.Text)

		// Check for activation word
		textLower := strings.ToLower(msg.Text)
		if !strings.Contains(textLower, "zapia") {
			continue // not for us
		}

		// Extract command after "zapia"
		idx := strings.Index(textLower, "zapia")
		command := strings.TrimSpace(msg.Text[idx+5:])
		if command == "" {
			whatsapp.SendMessage(conn, msg.From, "ZAPIA: Fala! Manda o comando depois de 'zapia'")
			continue
		}

		// Check for stop command
		cmdLower := strings.ToLower(command)
		if cmdLower == "para" || cmdLower == "stop" || cmdLower == "parar" {
			whatsapp.SendMessage(conn, msg.From, "ZAPIA: Parando monitoramento. Até mais! 👋")
			log.Println("Stop requested, exiting.")
			return
		}

		log.Printf("Executing command: %s", command)

		// Send to Claude Code via resume
		response, err := executeInClaude(sessionID, command)
		if err != nil {
			log.Printf("Claude error: %v", err)
			whatsapp.SendMessage(conn, msg.From, fmt.Sprintf("ZAPIA: Erro: %s", truncate(err.Error(), 200)))
			continue
		}

		// Truncate for WhatsApp
		response = truncate(response, 500)
		reply := "ZAPIA: " + response

		log.Printf("Sending reply: %s", truncate(reply, 100))
		if err := whatsapp.SendMessage(conn, msg.From, reply); err != nil {
			log.Printf("Failed to send reply: %v", err)
		}
	}
}

func createSession() (string, error) {
	cmd := exec.Command("claude", "-p", "--output-format", "json",
		"Você é o Zapia, um assistente que recebe comandos via WhatsApp. Responda de forma concisa (max 500 chars). Sempre em português.")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var result struct {
		SessionID string `json:"session_id"`
	}
	json.Unmarshal(out, &result)
	if result.SessionID == "" {
		return "", fmt.Errorf("no session_id in response")
	}
	return result.SessionID, nil
}

func executeInClaude(sessionID, command string) (string, error) {
	prompt := fmt.Sprintf("Comando recebido via WhatsApp: %s\n\nExecute o que foi pedido e responda de forma concisa (max 500 chars para WhatsApp).", command)

	cmd := exec.Command("claude", "-p",
		"--resume", sessionID,
		"--permission-mode", "auto",
		"--output-format", "json",
		prompt)

	out, err := cmd.Output()
	if err != nil {
		// Try to get stderr
		if exitErr, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("%s: %s", err, string(exitErr.Stderr))
		}
		return "", err
	}

	var result struct {
		Result string `json:"result"`
	}
	json.Unmarshal(out, &result)
	if result.Result == "" {
		return "(sem resposta)", nil
	}
	return result.Result, nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}
