package inertia

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strings"
	"time"
)

// SSR configures server-side rendering of full page loads.
//
// In production, run the SSR bundle built by @inertiajs/vite with node.
// In development, point URL at the Vite dev server's /__inertia_ssr endpoint.
//
// When rendering fails, the page falls back to client-side rendering and the
// error is reported with Config.ReportError.
type SSR struct {
	// URL is the SSR server's render endpoint.
	// It defaults to "http://127.0.0.1:13714/render".
	URL string

	// Client sends render requests. It defaults to a client with a 5 second timeout.
	Client *http.Client
}

var defaultSSRClient = &http.Client{Timeout: 5 * time.Second}

type ssrResponse struct {
	Head []string `json:"head"`
	Body string   `json:"body"`
}

func (s *SSR) render(ctx context.Context, page []byte) (head, body template.HTML, err error) {
	url := s.URL
	if url == "" {
		url = "http://127.0.0.1:13714/render"
	}
	client := s.Client
	if client == nil {
		client = defaultSSRClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(page))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", "", fmt.Errorf("status %d: %s", resp.StatusCode, bytes.TrimSpace(msg))
	}
	var out ssrResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", fmt.Errorf("decode response: %w", err)
	}
	if out.Body == "" {
		return "", "", fmt.Errorf("empty body")
	}
	return template.HTML(strings.Join(out.Head, "\n")), template.HTML(out.Body), nil
}
