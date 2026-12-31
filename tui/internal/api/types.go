package api

import (
	"time"

	"github.com/MohamedElashri/snipo/pkg/models"
)

type Meta struct {
	RequestID string    `json:"request_id"`
	Timestamp time.Time `json:"timestamp"`
	Version   string    `json:"version"`
}

type PaginationLinks struct {
	Self string  `json:"self"`
	Next *string `json:"next"`
	Prev *string `json:"prev"`
}

type Pagination struct {
	Page       int             `json:"page"`
	Limit      int             `json:"limit"`
	Total      int             `json:"total"`
	TotalPages int             `json:"totalPages"`
	Links      PaginationLinks `json:"links"`
}

type APIResponse struct {
	Data interface{} `json:"data"`
	Meta Meta        `json:"meta"`
}

type ListResponse struct {
	Data       interface{} `json:"data"`
	Pagination Pagination  `json:"pagination"`
	Meta       Meta        `json:"meta"`
}

type ErrorResponse struct {
	Error struct {
		Code      string      `json:"code"`
		Message   string      `json:"message"`
		Details   interface{} `json:"details,omitempty"`
		RequestID string      `json:"request_id"`
		Timestamp time.Time   `json:"timestamp"`
	} `json:"error"`
}

// RequestError carries the HTTP status and API code for a failed request.
type RequestError struct {
	StatusCode int
	Code       string
	details    interface{}
	message    string
}

func (e *RequestError) Error() string { return e.message }

// HasField reports whether the API returned a validation error for field.
func (e *RequestError) HasField(field string) bool {
	details, _ := e.details.([]interface{})
	for _, detail := range details {
		value, _ := detail.(map[string]interface{})
		if value["field"] == field {
			return true
		}
	}
	return false
}

type Snippet = models.Snippet
type File = models.SnippetFile
type Tag = models.Tag
type Folder = models.Folder
type SnippetInput = models.SnippetInput
type FileInput = models.SnippetFileInput
type TagInput = models.TagInput
type FolderInput = models.FolderInput

type HealthResponse struct {
	Status   string          `json:"status"`
	Database string          `json:"database"`
	Version  string          `json:"version"`
	Features map[string]bool `json:"features"`
}
