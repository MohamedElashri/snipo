//go:build e2e

package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

var client = &http.Client{Timeout: 2 * time.Second}

func apiURL() string {
	if base := os.Getenv("SNIPO_E2E_API_URL"); base != "" {
		return strings.TrimRight(base, "/")
	}
	return "http://localhost:8080/api/v1"
}

func healthURL() string {
	return strings.TrimSuffix(apiURL(), "/api/v1") + "/health"
}

func waitForServer(t *testing.T) {
	t.Helper()
	url := healthURL()
	deadline := time.Now().Add(30 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err != nil {
			status = err.Error()
		} else {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			status = resp.Status
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("server did not become ready at %s: %s", url, status)
}

func request(t *testing.T, method, url string, body []byte, wantStatus int, data any) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token := os.Getenv("SNIPO_E2E_API_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != wantStatus {
		response, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		t.Fatalf("%s %s returned %s, want %d: %s", method, url, resp.Status, wantStatus, response)
	}
	if data != nil {
		envelope := struct {
			Data any `json:"data"`
		}{Data: data}
		if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
			t.Fatalf("decode %s %s: %v", method, url, err)
		}
	}
}

func TestE2E_HealthCheck(t *testing.T) {
	waitForServer(t)
	var result struct {
		Status string `json:"status"`
	}
	request(t, http.MethodGet, healthURL(), nil, http.StatusOK, &result)
	if result.Status != "healthy" {
		t.Fatalf("expected healthy database, got %q", result.Status)
	}
}

func TestE2E_UnmatchedRequestID(t *testing.T) {
	waitForServer(t)
	const requestID = "e2e-unmatched-request"
	req, err := http.NewRequest(http.MethodGet, apiURL()+"/e2e-unmatched", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Request-ID", requestID)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("response status = %d, want 404", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Request-ID"); got != requestID {
		t.Errorf("response request ID = %q, want %q", got, requestID)
	}
}

func TestE2E_SnippetFlow(t *testing.T) {
	waitForServer(t)
	const title = "E2E Test Snippet"
	const content = "echo 'Hello World'"
	payload, err := json.Marshal(map[string]string{
		"title": title, "content": content, "language": "bash",
	})
	if err != nil {
		t.Fatal(err)
	}

	var created struct {
		ID string `json:"id"`
	}
	request(t, http.MethodPost, apiURL()+"/snippets", payload, http.StatusCreated, &created)
	if created.ID == "" {
		t.Fatal("created snippet has no ID")
	}

	url := apiURL() + "/snippets/" + created.ID
	t.Cleanup(func() {
		request(t, http.MethodDelete, url+"?permanent=true", nil, http.StatusNoContent, nil)
	})

	var saved struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	request(t, http.MethodGet, url, nil, http.StatusOK, &saved)
	if saved.Title != title || saved.Content != content {
		t.Fatalf("unexpected snippet: %+v", saved)
	}
}
