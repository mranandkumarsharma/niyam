// Package llm is a minimal client for OpenAI-compatible chat completion APIs
// (Gemini's OpenAI endpoint, Groq, a local Ollama, and others), used for
// optional ingestion-time summaries. Nothing in the pipeline requires it.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Client talks to one provider.
type Client struct {
	BaseURL string // e.g. https://generativelanguage.googleapis.com/v1beta/openai
	APIKey  string
	Model   string
	HTTP    *http.Client
}

// FromEnv builds a client from NIYAM_LLM_BASE_URL, NIYAM_LLM_API_KEY and
// NIYAM_LLM_MODEL. It returns nil when no key is set.
func FromEnv() *Client {
	key := os.Getenv("NIYAM_LLM_API_KEY")
	if key == "" {
		return nil
	}
	base := os.Getenv("NIYAM_LLM_BASE_URL")
	if base == "" {
		base = "https://generativelanguage.googleapis.com/v1beta/openai"
	}
	model := os.Getenv("NIYAM_LLM_MODEL")
	if model == "" {
		model = "gemini-2.5-flash"
	}
	return &Client{BaseURL: strings.TrimRight(base, "/"), APIKey: key, Model: model, HTTP: &http.Client{Timeout: 120 * time.Second}}
}

// Message is one chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ErrRateLimited is returned on HTTP 429 so callers can stop for the day.
var ErrRateLimited = errors.New("llm: rate limited")

// Complete returns the assistant's reply.
func (c *Client) Complete(ctx context.Context, msgs []Message, maxTokens int) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"model":       c.Model,
		"messages":    msgs,
		"temperature": 0.1,
		"max_tokens":  maxTokens,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode == http.StatusTooManyRequests {
		return "", ErrRateLimited
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("llm: status %d: %s", res.StatusCode, truncate(string(b), 300))
	}
	var out struct {
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", errors.New("llm: empty response")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
