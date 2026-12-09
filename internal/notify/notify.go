// Package notify sends operational alerts to Telegram Bot API and/or custom HTTP Webhooks.
package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Enteral11/nodepanel/internal/brand"
)

var httpClient = &http.Client{Timeout: 10 * time.Second}

// EventEnabled reports whether an event category ("quota", "login_fail", "cert") is subscribed.
func EventEnabled(settings map[string]string, event string) bool {
	if event == "test" {
		return true
	}
	raw := strings.TrimSpace(settings["notify_events"])
	if raw == "" {
		return false
	}
	for _, part := range strings.Split(raw, ",") {
		if strings.EqualFold(strings.TrimSpace(part), event) {
			return true
		}
	}
	return false
}

// Configured reports whether at least one notification target (Telegram or Webhook) is configured.
func Configured(settings map[string]string) bool {
	hasTG := strings.TrimSpace(settings["tg_bot_token"]) != "" && strings.TrimSpace(settings["tg_chat_id"]) != ""
	hasWH := strings.TrimSpace(settings["webhook_url"]) != ""
	return hasTG || hasWH
}

// Send delivers an alert message to all configured channels when event is enabled.
func Send(settings map[string]string, event, title, body string) error {
	if !Configured(settings) || !EventEnabled(settings, event) {
		return nil
	}
	var errs []string
	token := strings.TrimSpace(settings["tg_bot_token"])
	chatID := strings.TrimSpace(settings["tg_chat_id"])
	if token != "" && chatID != "" {
		if err := sendTelegram(token, chatID, title, body); err != nil {
			errs = append(errs, "Telegram: "+err.Error())
		}
	}
	if wh := strings.TrimSpace(settings["webhook_url"]); wh != "" {
		if err := sendWebhook(wh, event, title, body); err != nil {
			errs = append(errs, "Webhook: "+err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// SendAsync fires Send in a background goroutine so web requests never block on external APIs.
func SendAsync(settings map[string]string, event, title, body string) {
	if !Configured(settings) || !EventEnabled(settings, event) {
		return
	}
	// Copy map so caller mutations cannot race.
	cp := make(map[string]string, len(settings))
	for k, v := range settings {
		cp[k] = v
	}
	go func() {
		_ = Send(cp, event, title, body)
	}()
}

func sendTelegram(token, chatID, title, body string) error {
	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", url.PathEscape(token))
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     fmt.Sprintf("[%s] %s\n%s", brand.ProductName(), title, body),
		"disable_web_page_preview": true,
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func sendWebhook(rawURL, event, title, body string) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("Webhook 地址必须是有效的 http(s) URL")
	}
	payload := map[string]any{
		"source":    brand.ProductName(),
		"version":   brand.Version,
		"event":     event,
		"title":     title,
		"message":   body,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, rawURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "NodePanel/"+brand.Version)
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
