// Command maintenance-notes is the backend of the example maintenance-notes
// plugin. It stores notes in activation storage, calls the Runtime API for
// instance names, and logs a bounded line for every change.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/sdk/plugin"
)

const (
	notePrefix = "notes/"
	maxNotes   = 50
	maxBody    = 2000
)

type note struct {
	ID        string `json:"id"`
	ScopeKind string `json:"scopeKind"`
	ScopeID   string `json:"scopeId"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Severity  string `json:"severity"`
	Author    string `json:"author"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type noteInput struct {
	ScopeKind string `json:"scopeKind"`
	ScopeID   string `json:"scopeId"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Severity  string `json:"severity"`
}

type summary struct {
	Total      int            `json:"total"`
	BySeverity map[string]int `json:"bySeverity"`
	Latest     *note          `json:"latest,omitempty"`
}

type instanceSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type instancePage struct {
	Items []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"items"`
}

func main() {}

func init() {
	plugin.RunApp(newApp(plugin.Options{}))
}

func newApp(options plugin.Options) *plugin.App {
	app := plugin.NewApp(options)

	app.OnActivate(handleLifecycle)
	app.OnDeactivate(handleLifecycle)
	app.HandleHTTP("GET", "/health", handleHealth)
	app.HandleHTTP("GET", "/instances", handleInstances)
	app.HandleHTTP("GET", "/notes", handleListNotes)
	app.HandleHTTP("GET", "/summary", handleSummary)
	app.HandleHTTP("POST", "/notes", handleCreateNote)
	app.HandleHTTP("PATCH", "/notes/{id}", handleUpdateNote)
	app.HandleHTTP("DELETE", "/notes/{id}", handleDeleteNote)

	return app
}

func handleLifecycle(c *plugin.Context, lifecycle plugin.Lifecycle) error {
	return c.Log().Info("maintenance notes " + lifecycle.Event + " for workspace " + c.Invocation.WorkspaceID)
}

func handleHealth(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	keys, err := c.Storage().List(notePrefix, maxNotes)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	return writeJSON(http.StatusOK, map[string]any{
		"status": "ok",
		"notes":  len(keys),
		"settings": map[string]string{
			"authorName":      setting(c, "authorName", "Maintenance"),
			"defaultSeverity": setting(c, "defaultSeverity", "info"),
		},
	}), nil
}

func handleInstances(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	path := "/api/v1/workspaces/" + url.PathEscape(c.Invocation.WorkspaceID) + "/instances?limit=50"
	response, err := c.API().Request(plugin.APIRequest{Method: http.MethodGet, Path: path})
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	if response.Status != http.StatusOK {
		return plugin.HTTPResponse{}, &plugin.Error{
			Code:    plugin.CodePermissionDenied,
			Message: "the instance list could not be read: status " + strconv.Itoa(response.Status),
		}
	}

	var page instancePage
	if err := json.Unmarshal(response.Body, &page); err != nil {
		return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInternal, Message: "the instance list was not valid"}
	}

	summaries := make([]instanceSummary, 0, len(page.Items))
	for _, item := range page.Items {
		summaries = append(summaries, instanceSummary{ID: item.ID, Name: item.Name})
	}

	return writeJSON(http.StatusOK, map[string]any{"items": summaries, "count": len(summaries)}), nil
}

func handleListNotes(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	query, err := url.ParseQuery(request.Query)
	if err != nil {
		return plugin.HTTPResponse{}, badRequest("the query is not valid")
	}

	notes, err := loadNotes(c)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	kind := query.Get("scopeKind")
	scope := query.Get("scopeId")
	severity := query.Get("severity")
	filtered := make([]note, 0, len(notes))
	for _, item := range notes {
		if kind != "" && item.ScopeKind != kind {
			continue
		}

		if scope != "" && item.ScopeID != scope {
			continue
		}

		if severity != "" && item.Severity != severity {
			continue
		}

		filtered = append(filtered, item)
	}

	return writeJSON(http.StatusOK, map[string]any{"items": filtered, "count": len(filtered)}), nil
}

func handleSummary(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	query, err := url.ParseQuery(request.Query)
	if err != nil {
		return plugin.HTTPResponse{}, badRequest("the query is not valid")
	}

	notes, err := loadNotes(c)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	result := summary{BySeverity: map[string]int{"info": 0, "warn": 0, "critical": 0}}
	kind := query.Get("scopeKind")
	scope := query.Get("scopeId")
	for _, item := range notes {
		if kind != "" && item.ScopeKind != kind {
			continue
		}

		if scope != "" && item.ScopeID != scope {
			continue
		}

		result.Total++
		result.BySeverity[item.Severity]++
		if result.Latest == nil || item.UpdatedAt > result.Latest.UpdatedAt {
			copy := item
			result.Latest = &copy
		}
	}

	return writeJSON(http.StatusOK, result), nil
}

func handleCreateNote(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	var input noteInput
	if err := json.Unmarshal(request.Body, &input); err != nil {
		return plugin.HTTPResponse{}, badRequest("the note is not valid JSON")
	}

	if err := validateInput(&input, setting(c, "defaultSeverity", "info")); err != nil {
		return plugin.HTTPResponse{}, err
	}

	keys, err := c.Storage().List(notePrefix, maxNotes+1)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	if len(keys) >= maxNotes {
		return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeLimitExceeded, Message: "the note limit is reached"}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	author := inputAuthor(c, setting(c, "authorName", "Maintenance"))
	item := note{
		ID:        newID(),
		ScopeKind: input.ScopeKind,
		ScopeID:   input.ScopeID,
		Title:     input.Title,
		Body:      input.Body,
		Severity:  input.Severity,
		Author:    author,
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := saveNote(c, item); err != nil {
		return plugin.HTTPResponse{}, err
	}

	_ = c.Log().Info("note created " + item.ID + " for " + item.ScopeKind)
	_ = c.Log().Debug("note title " + item.Title)

	return writeJSON(http.StatusCreated, item), nil
}

func handleUpdateNote(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	id := request.Params["id"]
	existing, found, err := readNote(c, id)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	if !found {
		return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeNotFound, Message: "the note does not exist"}
	}

	var input noteInput
	if err := json.Unmarshal(request.Body, &input); err != nil {
		return plugin.HTTPResponse{}, badRequest("the note is not valid JSON")
	}

	if input.Title != "" {
		existing.Title = strings.TrimSpace(input.Title)
	}

	if input.Body != "" {
		existing.Body = strings.TrimSpace(input.Body)
	}

	if input.Severity != "" {
		existing.Severity = input.Severity
	}

	if err := validateExisting(&existing); err != nil {
		return plugin.HTTPResponse{}, err
	}

	existing.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveNote(c, existing); err != nil {
		return plugin.HTTPResponse{}, err
	}

	_ = c.Log().Info("note updated " + existing.ID)

	return writeJSON(http.StatusOK, existing), nil
}

func handleDeleteNote(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	id := request.Params["id"]
	if _, found, err := readNote(c, id); err != nil {
		return plugin.HTTPResponse{}, err
	} else if !found {
		return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeNotFound, Message: "the note does not exist"}
	}

	if err := c.Storage().Delete(notePrefix + id); err != nil {
		return plugin.HTTPResponse{}, err
	}

	_ = c.Log().Info("note deleted " + id)

	return plugin.HTTPResponse{Status: http.StatusNoContent}, nil
}

func loadNotes(c *plugin.Context) ([]note, error) {
	keys, err := c.Storage().List(notePrefix, maxNotes)
	if err != nil {
		return nil, err
	}

	notes := make([]note, 0, len(keys))
	for _, key := range keys {
		raw, found, err := c.Storage().Get(key)
		if err != nil {
			return nil, err
		}

		if !found {
			continue
		}

		var item note
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}

		notes = append(notes, item)
	}

	sort.SliceStable(notes, func(i, j int) bool {
		return notes[i].UpdatedAt > notes[j].UpdatedAt
	})

	return notes, nil
}

func readNote(c *plugin.Context, id string) (note, bool, error) {
	if !validID(id) {
		return note{}, false, nil
	}

	raw, found, err := c.Storage().Get(notePrefix + id)
	if err != nil || !found {
		return note{}, false, err
	}

	var item note
	if err := json.Unmarshal(raw, &item); err != nil {
		return note{}, false, nil
	}

	return item, true, nil
}

func saveNote(c *plugin.Context, item note) error {
	encoded, err := json.Marshal(item)
	if err != nil {
		return err
	}

	return c.Storage().Put(notePrefix+item.ID, encoded)
}

func validateInput(input *noteInput, fallbackSeverity string) error {
	input.ScopeKind = strings.ToLower(strings.TrimSpace(input.ScopeKind))
	input.ScopeID = strings.TrimSpace(input.ScopeID)
	input.Title = strings.TrimSpace(input.Title)
	input.Body = strings.TrimSpace(input.Body)
	input.Severity = strings.ToLower(strings.TrimSpace(input.Severity))
	if input.Severity == "" {
		input.Severity = fallbackSeverity
	}

	switch input.ScopeKind {
	case "workspace", "group", "application", "instance":
	default:
		return badRequest("scopeKind must be workspace, group, application or instance")
	}

	if input.ScopeID == "" || len(input.ScopeID) > 128 {
		return badRequest("scopeId is required and at most 128 characters")
	}

	if err := validateExisting(&note{Title: input.Title, Body: input.Body, Severity: input.Severity}); err != nil {
		return err
	}

	return nil
}

func validateExisting(item *note) error {
	if item.Title == "" || len(item.Title) > 120 {
		return badRequest("title is required and at most 120 characters")
	}

	if item.Body == "" || len(item.Body) > maxBody {
		return badRequest("body is required and at most 2000 characters")
	}

	switch item.Severity {
	case "info", "warn", "critical":
	default:
		return badRequest("severity must be info, warn or critical")
	}

	return nil
}

func badRequest(message string) *plugin.Error {
	return &plugin.Error{Code: plugin.CodeInvalidRequest, Message: message}
}

func setting(c *plugin.Context, name, fallback string) string {
	if value := strings.TrimSpace(c.Invocation.Settings[name]); value != "" {
		return value
	}

	return fallback
}

func inputAuthor(c *plugin.Context, fallback string) string {
	if c.Invocation.Principal != nil && strings.TrimSpace(c.Invocation.Principal.Name) != "" {
		return c.Invocation.Principal.Name
	}

	return fallback
}

func newID() string {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}

	return hex.EncodeToString(buffer)
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}

	for _, symbol := range id {
		if (symbol < 'a' || symbol > 'z') && (symbol < '0' || symbol > '9') {
			return false
		}
	}

	return true
}

func writeJSON(status int, value any) plugin.HTTPResponse {
	body, err := json.Marshal(value)
	if err != nil {
		body = []byte(`{"error":"encode"}`)
		status = http.StatusInternalServerError
	}

	return plugin.HTTPResponse{
		Status:  status,
		Headers: map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
		Body:    body,
	}
}
