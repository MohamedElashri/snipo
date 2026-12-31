package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
