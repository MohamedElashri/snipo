package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestListPaginationAndFilters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/snipo/api/v1/snippets" {
			t.Errorf("path = %s", r.URL.Path)
		}
		for key, want := range map[string]string{"page": "2", "limit": "20", "q": "hello & world", "tag_ids": "1,2", "folder_ids": "3,4"} {
			if got := r.URL.Query().Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing token")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"snippet-21","title":"Second page"}],"pagination":{"page":2,"limit":20,"total":160,"totalPages":8}}`)
	}))
	defer server.Close()
	client := NewClient(" "+server.URL+"/snipo/// ", "token")
	snippets, pagination, err := client.ListSnippets(2, 20, "hello & world", []int{1, 2}, []int{3, 4}, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(snippets) != 1 || snippets[0].ID != "snippet-21" {
		t.Fatalf("snippets = %+v", snippets)
	}
	if pagination.TotalPages != 8 || pagination.Page != 2 {
		t.Fatalf("pagination = %+v", pagination)
	}
}

func TestRedirectNeverForwardsCredentials(t *testing.T) {
	hits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = fmt.Fprint(w, `{"data":{"id":"unexpected"}}`)
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	_, err := NewClient(origin.URL, "test-only-token").GetSnippet("example")
	if err == nil {
		t.Error("API redirect accepted")
	}
	if hits != 0 {
		t.Fatal("redirect target received an authenticated request")
	}
}

func TestCreateSendsHTMLContentWithoutHTMLEscaping(t *testing.T) {
	const content = "<p>Notes & examples</p>"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if !strings.Contains(string(body), content) {
			t.Errorf("request did not contain the original HTML: %s", body)
		}
		_, _ = fmt.Fprint(w, `{"data":{"id":"snippet-1","title":"Notes"}}`)
	}))
	defer server.Close()
	client := NewClient(server.URL, "test-token")
	if _, err := client.CreateSnippet(SnippetInput{Title: "Notes", Content: content, Language: "html"}); err != nil {
		t.Fatal(err)
	}
}

func TestSnippetIDIsPathEscaped(t *testing.T) {
	const id = "../admin/settings?foo=bar#baz"
	wantEscaped := "/api/v1/snippets/" + url.PathEscape(id)
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.EscapedPath())
		if r.URL.RawQuery != "" {
			t.Errorf("unexpected query %q on %s", r.URL.RawQuery, r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":{"id":"ok"}}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token")
	if _, err := client.GetSnippet(id); err != nil {
		t.Fatal(err)
	}
	if _, err := client.UpdateSnippet(id, SnippetInput{Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteSnippet(id); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ToggleFavorite(id); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET " + wantEscaped,
		"PUT " + wantEscaped,
		"DELETE " + wantEscaped,
		"POST " + wantEscaped + "/favorite",
	}
	if len(seen) != len(want) {
		t.Fatalf("seen = %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Errorf("request %d = %q, want %q", i, seen[i], want[i])
		}
	}
}

func TestResponseBodyLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := strings.Repeat("a", 64*1024)
		remaining := maxResponseBodyBytes + 1
		for remaining > 0 {
			n := len(chunk)
			if remaining < n {
				n = remaining
			}
			if _, err := io.WriteString(w, chunk[:n]); err != nil {
				return
			}
			remaining -= n
		}
	}))
	defer server.Close()

	_, err := NewClient(server.URL, "test-token").Health()
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected response size error, got %v", err)
	}
}

func TestNonJSONErrorBodyTruncated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, strings.Repeat("x", maxErrorBodyBytes+200))
	}))
	defer server.Close()

	_, err := NewClient(server.URL, "test-token").Health()
	if err == nil {
		t.Fatal("expected error for 502 response")
	}
	if !strings.Contains(err.Error(), "... (truncated)") {
		t.Fatalf("expected truncated marker, got %q", err.Error())
	}
	if len(err.Error()) > maxErrorBodyBytes+100 {
		t.Fatalf("error message too long: %d bytes", len(err.Error()))
	}
}

func TestValidateServerURL(t *testing.T) {
	valid := []string{
		"https://snipo.example.com",
		"https://snipo.example.com/subpath",
		"http://localhost:8080",
		"HTTP://127.0.0.1:8080",
	}
	for _, raw := range valid {
		if err := ValidateServerURL(raw); err != nil {
			t.Errorf("ValidateServerURL(%q) unexpected error: %v", raw, err)
		}
	}

	invalid := []string{
		"",
		"not-a-url",
		"ftp://snipo.example.com",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"https://user:pass@snipo.example.com",
		"http://token@snipo.example.com",
		"https://@snipo.example.com",
		"https://",
	}
	for _, raw := range invalid {
		if err := ValidateServerURL(raw); err == nil {
			t.Errorf("ValidateServerURL(%q) expected error, got nil", raw)
		}
	}

	if _, err := NewClient("https://user:pass@snipo.example.com", "test-token").Health(); err == nil {
		t.Fatal("expected doRequest to reject URL with embedded credentials")
	}
	if _, err := NewClient("file:///etc/passwd", "test-token").Health(); err == nil {
		t.Fatal("expected doRequest to reject non-http(s) URL")
	}
}
