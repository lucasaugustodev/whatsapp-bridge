package whatsapp

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/lucasaugustodev/whatsapp-bridge/cdp"
)

//go:embed observer.js
var observerJS string

// Message represents a WhatsApp message.
type Message struct {
	From    string `json:"from"`
	Text    string `json:"text"`
	Time    string `json:"time"`
	IsGroup bool   `json:"isGroup"`
}

// ContactResult represents a search result for a contact.
type ContactResult struct {
	Name        string `json:"name"`
	LastMessage string `json:"lastMessage,omitempty"`
}

var (
	messageQueue []Message
	mqMu         sync.Mutex
	msgChan      chan Message
	observerDone bool
	observerMu   sync.Mutex
)

func init() {
	msgChan = make(chan Message, 100)
}

// InjectMessageObserver injects the MutationObserver JS into WhatsApp.
func InjectMessageObserver(conn *cdp.Connection) error {
	observerMu.Lock()
	defer observerMu.Unlock()

	if observerDone {
		return nil
	}

	// Subscribe to console events to capture __WAMSG__ messages
	conn.Subscribe("Runtime.consoleAPICalled", func(params json.RawMessage) {
		var event struct {
			Type string `json:"type"`
			Args []struct {
				Type  string `json:"type"`
				Value string `json:"value"`
			} `json:"args"`
		}
		if err := json.Unmarshal(params, &event); err != nil {
			return
		}

		for _, arg := range event.Args {
			if strings.HasPrefix(arg.Value, "__WAMSG__") {
				jsonStr := strings.TrimPrefix(arg.Value, "__WAMSG__")
				var msg Message
				if err := json.Unmarshal([]byte(jsonStr), &msg); err != nil {
					log.Printf("Failed to parse WAMSG: %v", err)
					continue
				}
				log.Printf("New message from %s: %s", msg.From, msg.Text)

				mqMu.Lock()
				messageQueue = append(messageQueue, msg)
				mqMu.Unlock()

				// Non-blocking send to channel
				select {
				case msgChan <- msg:
				default:
				}
			}
		}
	})

	// Inject the observer JavaScript
	_, err := conn.Send("Runtime.evaluate", map[string]interface{}{
		"expression":    observerJS,
		"returnByValue": true,
	})
	if err != nil {
		return fmt.Errorf("failed to inject observer: %w", err)
	}

	observerDone = true
	log.Printf("Message observer injected")
	return nil
}

// ReInjectObserver forces re-injection of the observer (e.g., after page reload).
func ReInjectObserver(conn *cdp.Connection) error {
	observerMu.Lock()
	observerDone = false
	observerMu.Unlock()
	return InjectMessageObserver(conn)
}

// WaitForMessage blocks until a new message arrives or timeout.
func WaitForMessage(conn *cdp.Connection, timeout int, contactFilter string) (*Message, error) {
	if err := InjectMessageObserver(conn); err != nil {
		return nil, err
	}

	if timeout <= 0 {
		timeout = 300
	}

	timer := time.NewTimer(time.Duration(timeout) * time.Second)
	defer timer.Stop()

	for {
		select {
		case msg := <-msgChan:
			if contactFilter != "" {
				if !strings.Contains(strings.ToLower(msg.From), strings.ToLower(contactFilter)) {
					continue
				}
			}
			return &msg, nil
		case <-timer.C:
			return nil, fmt.Errorf("timeout after %d seconds waiting for new message", timeout)
		}
	}
}

// GetPendingMessages returns all queued messages and clears the queue.
func GetPendingMessages(conn *cdp.Connection) []Message {
	_ = InjectMessageObserver(conn)

	// Also drain the channel
	for {
		select {
		case <-msgChan:
		default:
			goto done
		}
	}
done:

	mqMu.Lock()
	defer mqMu.Unlock()

	msgs := make([]Message, len(messageQueue))
	copy(msgs, messageQueue)
	messageQueue = messageQueue[:0]
	return msgs
}

// SendMessage opens a contact's chat and sends a message.
func SendMessage(conn *cdp.Connection, contact, text string) error {
	// Step 1: Click the search/new chat area to focus it
	// Use the search box in the side panel
	jsClickSearch := `
	(function() {
		// Try clicking the search box
		var search = document.querySelector('[data-testid="chat-list-search"]');
		if (!search) search = document.querySelector('[contenteditable="true"][data-testid="chat-list-search"]');
		if (!search) {
			// Try the search icon button
			var btn = document.querySelector('[data-testid="search"]') || document.querySelector('button[aria-label*="Search"]') || document.querySelector('button[aria-label*="search"]') || document.querySelector('[data-testid="chat-list-search-container"]');
			if (btn) { btn.click(); return 'clicked_search_btn'; }
			return 'search_not_found';
		}
		search.focus();
		search.click();
		return 'focused_search';
	})();
	`
	res, err := evalJS(conn, jsClickSearch)
	if err != nil {
		return fmt.Errorf("failed to open search: %w", err)
	}
	log.Printf("Search click result: %s", res)
	time.Sleep(500 * time.Millisecond)

	// Step 2: Clear search box and type contact name
	jsClearSearch := `
	(function() {
		var el = document.querySelector('[data-testid="chat-list-search"]');
		if (!el) {
			var inputs = document.querySelectorAll('[contenteditable="true"]');
			for (var i = 0; i < inputs.length; i++) {
				var p = inputs[i].getAttribute('data-testid') || '';
				if (p.indexOf('search') >= 0 || inputs[i].closest('[data-testid*="search"]')) {
					el = inputs[i];
					break;
				}
			}
		}
		if (!el) {
			// Last resort: look for the search input by role
			el = document.querySelector('div[role="textbox"][title*="Search"]') || document.querySelector('div[role="textbox"][title*="search"]');
		}
		if (!el) return 'search_input_not_found';
		el.focus();
		el.textContent = '';
		return 'cleared';
	})();
	`
	_, err = evalJS(conn, jsClearSearch)
	if err != nil {
		return fmt.Errorf("failed to clear search: %w", err)
	}
	time.Sleep(300 * time.Millisecond)

	// Type the contact name char by char
	if err := typeText(conn, contact); err != nil {
		return fmt.Errorf("failed to type contact name: %w", err)
	}
	time.Sleep(1500 * time.Millisecond) // Wait for search results

	// Step 3: Find matching contact and get coordinates, then click via CDP mouse
	jsFindResult := fmt.Sprintf(`
	(function() {
		var target = %q;
		var targetLower = target.toLowerCase();
		var selectors = ['[data-testid="cell-frame-container"]','[data-testid="chat-list-item"]','div[role="listitem"]','div[role="row"]'];
		for (var s = 0; s < selectors.length; s++) {
			var cells = document.querySelectorAll(selectors[s]);
			for (var i = 0; i < cells.length; i++) {
				var title = cells[i].querySelector('span[title]');
				if (!title) {
					var spans = cells[i].querySelectorAll('span');
					for (var j = 0; j < spans.length; j++) { if (spans[j].title) { title = spans[j]; break; } }
				}
				var match = false;
				if (title && title.title.toLowerCase().indexOf(targetLower) >= 0) match = true;
				if (!match && title && title.textContent.toLowerCase().indexOf(targetLower) >= 0) match = true;
				if (match) {
					var rect = cells[i].getBoundingClientRect();
					return JSON.stringify({found:true, x:Math.round(rect.x+rect.width/2), y:Math.round(rect.y+rect.height/2), name:title.title||title.textContent});
				}
			}
		}
		return JSON.stringify({found:false});
	})();
	`, contact)

	res, err = evalJS(conn, jsFindResult)
	if err != nil {
		return fmt.Errorf("failed to find contact: %w", err)
	}

	var findResult struct {
		Found bool   `json:"found"`
		X     int    `json:"x"`
		Y     int    `json:"y"`
		Name  string `json:"name"`
	}
	json.Unmarshal([]byte(res), &findResult)
	if !findResult.Found {
		return fmt.Errorf("contact '%s' not found in search results", contact)
	}

	log.Printf("Found contact %q at (%d,%d), clicking via CDP mouse", findResult.Name, findResult.X, findResult.Y)
	if err := conn.DispatchMouseClick(findResult.X, findResult.Y); err != nil {
		return fmt.Errorf("failed to click contact: %w", err)
	}
	time.Sleep(1500 * time.Millisecond) // Wait for chat to open

	// Step 4: Find compose box coords and click via CDP mouse
	jsFindCompose := `
	(function() {
		var compose = document.querySelector('[data-testid="conversation-compose-box-input"]');
		if (!compose) compose = document.querySelector('footer div[contenteditable="true"]');
		if (!compose) {
			var editables = document.querySelectorAll('footer div[contenteditable="true"], div[data-testid="conversation-compose-box-input"]');
			if (editables.length > 0) compose = editables[editables.length - 1];
		}
		if (!compose) return JSON.stringify({found:false});
		var rect = compose.getBoundingClientRect();
		compose.focus();
		return JSON.stringify({found:true, x:Math.round(rect.x+rect.width/2), y:Math.round(rect.y+rect.height/2)});
	})();
	`
	res, err = evalJS(conn, jsFindCompose)
	if err != nil {
		return fmt.Errorf("failed to find compose box: %w", err)
	}
	var composeResult struct {
		Found bool `json:"found"`
		X     int  `json:"x"`
		Y     int  `json:"y"`
	}
	json.Unmarshal([]byte(res), &composeResult)
	if !composeResult.Found {
		return fmt.Errorf("compose box not found - chat may not have opened")
	}
	log.Printf("Compose box at (%d,%d), clicking via CDP mouse", composeResult.X, composeResult.Y)
	conn.DispatchMouseClick(composeResult.X, composeResult.Y)
	time.Sleep(500 * time.Millisecond)

	// Step 5: Type the message
	if err := typeText(conn, text); err != nil {
		return fmt.Errorf("failed to type message: %w", err)
	}
	time.Sleep(300 * time.Millisecond)

	// Step 6: Press Enter to send
	if err := pressEnter(conn); err != nil {
		return fmt.Errorf("failed to press Enter: %w", err)
	}

	log.Printf("Message sent to %s: %s", contact, text)
	return nil
}

// SearchContact finds contacts by name.
func SearchContact(conn *cdp.Connection, name string) ([]ContactResult, error) {
	// Click search
	jsClickSearch := `
	(function() {
		var search = document.querySelector('[data-testid="chat-list-search"]');
		if (!search) {
			var btn = document.querySelector('[data-testid="search"]') || document.querySelector('button[aria-label*="Search"]');
			if (btn) { btn.click(); return 'clicked_btn'; }
			return 'not_found';
		}
		search.focus();
		search.click();
		return 'focused';
	})();
	`
	_, err := evalJS(conn, jsClickSearch)
	if err != nil {
		return nil, fmt.Errorf("failed to open search: %w", err)
	}
	time.Sleep(500 * time.Millisecond)

	// Clear and type
	jsClear := `
	(function() {
		var el = document.querySelector('[data-testid="chat-list-search"]');
		if (!el) {
			var inputs = document.querySelectorAll('[contenteditable="true"]');
			for (var i = 0; i < inputs.length; i++) {
				if (inputs[i].closest('[data-testid*="search"]')) { el = inputs[i]; break; }
			}
		}
		if (el) { el.focus(); el.textContent = ''; return 'ok'; }
		return 'not_found';
	})();
	`
	_, err = evalJS(conn, jsClear)
	if err != nil {
		return nil, fmt.Errorf("failed to clear search: %w", err)
	}
	time.Sleep(200 * time.Millisecond)

	if err := typeText(conn, name); err != nil {
		return nil, fmt.Errorf("failed to type search: %w", err)
	}
	time.Sleep(1500 * time.Millisecond)

	// Read results
	jsReadResults := `
	(function() {
		var results = [];
		var cells = document.querySelectorAll('[data-testid="cell-frame-container"]');
		if (cells.length === 0) cells = document.querySelectorAll('[data-testid="chat-list-item"]');
		if (cells.length === 0) cells = document.querySelectorAll('div[role="listitem"]');
		if (cells.length === 0) cells = document.querySelectorAll('div[role="row"]');

		for (var i = 0; i < Math.min(cells.length, 10); i++) {
			var titleEl = cells[i].querySelector('span[title]');
			if (!titleEl) continue;
			var name = titleEl.title || titleEl.textContent || '';

			// Get last message preview
			var preview = '';
			var spans = cells[i].querySelectorAll('span[title]');
			if (spans.length > 1) {
				preview = spans[spans.length - 1].title || '';
			}
			if (!preview) {
				var msgPreview = cells[i].querySelector('[data-testid="last-msg-status"]');
				if (msgPreview) preview = msgPreview.textContent || '';
			}

			results.push({name: name, lastMessage: preview});
		}

		return JSON.stringify(results);
	})();
	`
	res, err := evalJS(conn, jsReadResults)
	if err != nil {
		return nil, fmt.Errorf("failed to read search results: %w", err)
	}

	var contacts []ContactResult
	if err := json.Unmarshal([]byte(res), &contacts); err != nil {
		// If it's not valid JSON, return empty
		log.Printf("Failed to parse search results: %v (raw: %s)", err, res)
		return []ContactResult{}, nil
	}

	// Clear search by pressing Escape
	pressEscape(conn)

	return contacts, nil
}

// evalJS evaluates JavaScript in the page and returns the string result.
func evalJS(conn *cdp.Connection, expression string) (string, error) {
	raw, err := conn.Send("Runtime.evaluate", map[string]interface{}{
		"expression":    expression,
		"returnByValue": true,
	})
	if err != nil {
		return "", err
	}

	var result struct {
		Result struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	if result.ExceptionDetails != nil {
		return "", fmt.Errorf("JS error: %s", result.ExceptionDetails.Text)
	}

	return result.Result.Value, nil
}

// typeText types text char by char using CDP Input.dispatchKeyEvent.
func typeText(conn *cdp.Connection, text string) error {
	for _, ch := range text {
		charStr := string(ch)

		// insertText handles unicode properly
		_, err := conn.Send("Input.insertText", map[string]interface{}{
			"text": charStr,
		})
		if err != nil {
			// Fallback to dispatchKeyEvent
			_, err = conn.Send("Input.dispatchKeyEvent", map[string]interface{}{
				"type": "char",
				"text": charStr,
			})
			if err != nil {
				return err
			}
		}

		time.Sleep(30 * time.Millisecond) // Small delay between chars
	}
	return nil
}

// pressEnter sends an Enter keypress.
func pressEnter(conn *cdp.Connection) error {
	_, err := conn.Send("Input.dispatchKeyEvent", map[string]interface{}{
		"type":                  "keyDown",
		"key":                   "Enter",
		"code":                  "Enter",
		"windowsVirtualKeyCode": 13,
		"nativeVirtualKeyCode":  13,
	})
	if err != nil {
		return err
	}
	_, err = conn.Send("Input.dispatchKeyEvent", map[string]interface{}{
		"type":                  "keyUp",
		"key":                   "Enter",
		"code":                  "Enter",
		"windowsVirtualKeyCode": 13,
		"nativeVirtualKeyCode":  13,
	})
	return err
}

// pressEscape sends an Escape keypress.
func pressEscape(conn *cdp.Connection) error {
	_, err := conn.Send("Input.dispatchKeyEvent", map[string]interface{}{
		"type":                  "keyDown",
		"key":                   "Escape",
		"code":                  "Escape",
		"windowsVirtualKeyCode": 27,
		"nativeVirtualKeyCode":  27,
	})
	if err != nil {
		return err
	}
	_, err = conn.Send("Input.dispatchKeyEvent", map[string]interface{}{
		"type":                  "keyUp",
		"key":                   "Escape",
		"code":                  "Escape",
		"windowsVirtualKeyCode": 27,
		"nativeVirtualKeyCode":  27,
	})
	return err
}
