package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxResponseBodyBytes = 32 << 20 // 32 MiB
	maxErrorBodyBytes    = 512
)

type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// ValidateServerURL ensures rawURL uses http or https with a host and no embedded credentials.
func ValidateServerURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid server URL: expected http:// or https:// URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("invalid server URL scheme %q: only http and https are allowed", parsed.Scheme)
	}
	if parsed.User != nil {
		return fmt.Errorf("server URL must not include embedded credentials")
	}
	return nil
}

func (c *Client) doRequest(method, path string, body interface{}, result interface{}) error {
	if err := ValidateServerURL(c.baseURL); err != nil {
		return err
	}
	var reqBody io.Reader
	if body != nil {
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(body); err != nil {
			return fmt.Errorf("failed to marshal request: %w", err)
		}
		reqBody = &buffer
	}

	req, err := http.NewRequest(method, c.baseURL+path, reqBody)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("API redirect refused (status %d); configure the final Snipo URL", resp.StatusCode)
	}
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes+1))
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}
	if len(respBody) > maxResponseBodyBytes {
		return fmt.Errorf("response body exceeds %d bytes", maxResponseBodyBytes)
	}

	if resp.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/api/v1/templates?") {
		return ErrTemplatesUnavailable
	}
	if resp.StatusCode >= 400 {
		var errResp ErrorResponse
		if err := json.Unmarshal(respBody, &errResp); err != nil {
			return &RequestError{
				StatusCode: resp.StatusCode,
				message:    fmt.Sprintf("API error (status %d): %s", resp.StatusCode, truncateErrorBody(respBody)),
			}
		}
		errMsg := errResp.Error.Message
		if errResp.Error.Details != nil {
			if detailsSlice, ok := errResp.Error.Details.([]interface{}); ok {
				var detStrs []string
				for _, d := range detailsSlice {
					detStrs = append(detStrs, fmt.Sprint(d))
				}
				if len(detStrs) > 0 {
					errMsg = fmt.Sprintf("%s: %s", errMsg, strings.Join(detStrs, ", "))
				}
			} else {
				errMsg = fmt.Sprintf("%s: %v", errMsg, errResp.Error.Details)
			}
		}
		return &RequestError{
			StatusCode: resp.StatusCode,
			Code:       errResp.Error.Code,
			details:    errResp.Error.Details,
			message:    "API error: " + errMsg,
		}
	}

	if result != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, result); err != nil {
			return fmt.Errorf("failed to parse response: %w", err)
		}
	}

	return nil
}

func truncateErrorBody(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) <= maxErrorBodyBytes {
		return s
	}
	n := maxErrorBodyBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "... (truncated)"
}

func (c *Client) Health() (*HealthResponse, error) {
	var response struct {
		Data HealthResponse `json:"data"`
		Meta Meta           `json:"meta"`
	}
	if err := c.doRequest("GET", "/health", nil, &response); err != nil {
		return nil, err
	}
	return &response.Data, nil
}

func (c *Client) ListSnippets(page, limit int, query string, tagIDs, folderIDs []int, language string, favorite, archived *bool, kind ...string) ([]Snippet, *Pagination, error) {
	params := url.Values{}
	if len(kind) > 0 {
		params.Set("kind", kind[0])
	}
	if page > 0 {
		params.Set("page", strconv.Itoa(page))
	}
	if limit > 0 {
		params.Set("limit", strconv.Itoa(limit))
	}
	if query != "" {
		params.Set("q", query)
	}
	if language != "" {
		params.Set("language", language)
	}
	if favorite != nil {
		params.Set("favorite", strconv.FormatBool(*favorite))
	}
	if archived != nil {
		params.Set("is_archived", strconv.FormatBool(*archived))
	}
	for key, ids := range map[string][]int{"tag_ids": tagIDs, "folder_ids": folderIDs} {
		if len(ids) > 0 {
			values := make([]string, len(ids))
			for i, id := range ids {
				values[i] = strconv.Itoa(id)
			}
			params.Set(key, strings.Join(values, ","))
		}
	}

	path := "/api/v1/snippets"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var response ListResponse
	if err := c.doRequest("GET", path, nil, &response); err != nil {
		return nil, nil, err
	}

	snippetsData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, nil, err
	}

	var snippets []Snippet
	if err := json.Unmarshal(snippetsData, &snippets); err != nil {
		return nil, nil, err
	}

	return snippets, &response.Pagination, nil
}

func (c *Client) GetSnippet(id string) (*Snippet, error) {
	var response APIResponse
	if err := c.doRequest("GET", fmt.Sprintf("/api/v1/snippets/%s", url.PathEscape(id)), nil, &response); err != nil {
		return nil, err
	}

	snippetData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var snippet Snippet
	if err := json.Unmarshal(snippetData, &snippet); err != nil {
		return nil, err
	}

	return &snippet, nil
}

func (c *Client) CreateSnippet(input SnippetInput) (*Snippet, error) {
	var response APIResponse
	if err := c.doRequest("POST", "/api/v1/snippets", input, &response); err != nil {
		return nil, err
	}

	snippetData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var snippet Snippet
	if err := json.Unmarshal(snippetData, &snippet); err != nil {
		return nil, err
	}

	return &snippet, nil
}

func (c *Client) UpdateSnippet(id string, input SnippetInput) (*Snippet, error) {
	var response APIResponse
	if err := c.doRequest("PUT", fmt.Sprintf("/api/v1/snippets/%s", url.PathEscape(id)), input, &response); err != nil {
		return nil, err
	}

	snippetData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var snippet Snippet
	if err := json.Unmarshal(snippetData, &snippet); err != nil {
		return nil, err
	}

	return &snippet, nil
}

func (c *Client) DeleteSnippet(id string) error {
	return c.doRequest("DELETE", fmt.Sprintf("/api/v1/snippets/%s", url.PathEscape(id)), nil, nil)
}

func (c *Client) ToggleFavorite(id string) (*Snippet, error) {
	var response APIResponse
	if err := c.doRequest("POST", fmt.Sprintf("/api/v1/snippets/%s/favorite", url.PathEscape(id)), nil, &response); err != nil {
		return nil, err
	}

	snippetData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var snippet Snippet
	if err := json.Unmarshal(snippetData, &snippet); err != nil {
		return nil, err
	}

	return &snippet, nil
}

func (c *Client) ListTags() ([]Tag, error) {
	var response ListResponse
	if err := c.doRequest("GET", "/api/v1/tags", nil, &response); err != nil {
		return nil, err
	}

	tagsData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var tags []Tag
	if err := json.Unmarshal(tagsData, &tags); err != nil {
		return nil, err
	}

	return tags, nil
}

func (c *Client) CreateTag(input TagInput) (*Tag, error) {
	var response APIResponse
	if err := c.doRequest("POST", "/api/v1/tags", input, &response); err != nil {
		return nil, err
	}

	tagData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var tag Tag
	if err := json.Unmarshal(tagData, &tag); err != nil {
		return nil, err
	}

	return &tag, nil
}

func (c *Client) ListFolders() ([]Folder, error) {
	var response ListResponse
	if err := c.doRequest("GET", "/api/v1/folders", nil, &response); err != nil {
		return nil, err
	}

	foldersData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var folders []Folder
	if err := json.Unmarshal(foldersData, &folders); err != nil {
		return nil, err
	}

	return folders, nil
}

func (c *Client) CreateFolder(input FolderInput) (*Folder, error) {
	var response APIResponse
	if err := c.doRequest("POST", "/api/v1/folders", input, &response); err != nil {
		return nil, err
	}

	folderData, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var folder Folder
	if err := json.Unmarshal(folderData, &folder); err != nil {
		return nil, err
	}

	return &folder, nil
}

// GetLanguages fetches the list of allowed snippet programming languages from the backend
func (c *Client) GetLanguages() ([]string, error) {
	var response APIResponse
	if err := c.doRequest("GET", "/api/v1/metadata/languages", nil, &response); err != nil {
		return nil, err
	}

	dataBytes, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}

	var data struct {
		Languages []string `json:"languages"`
	}
	if err := json.Unmarshal(dataBytes, &data); err != nil {
		return nil, err
	}

	return data.Languages, nil
}
