// Command operations is the backend of the example operations plugin. It
// records workspace events, runs a scheduled health check against an approved
// outbound host with a secret token, and serves the dashboard status page.
package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/sdk/plugin"
)

const (
	countersKey = "ops/counters"
	eventsKey   = "ops/events"
	checkKey    = "ops/last-check"

	maxEvents       = 25
	maxSummaryBytes = 160
)

type counters struct {
	Checks       int `json:"checks"`
	FailedChecks int `json:"failedChecks"`
	Events       int `json:"events"`
	Alerts       int `json:"alerts"`
}

type eventRecord struct {
	Type     string `json:"type"`
	Resource string `json:"resource,omitempty"`
	State    string `json:"state,omitempty"`
	At       string `json:"at,omitempty"`
	Alert    bool   `json:"alert"`
}

type checkRecord struct {
	Check     int    `json:"check"`
	URL       string `json:"url"`
	Status    int    `json:"status"`
	OK        bool   `json:"ok"`
	Summary   string `json:"summary"`
	TokenUsed bool   `json:"tokenUsed"`
	At        string `json:"at"`
}

type statusView struct {
	Counters counters      `json:"counters"`
	Events   []eventRecord `json:"events"`
	Check    *checkRecord  `json:"lastCheck,omitempty"`
	URL      string        `json:"statusURL"`
}

func main() {}

func init() {
	plugin.RunApp(newApp(plugin.Options{}))
}

func newApp(options plugin.Options) *plugin.App {
	app := plugin.NewApp(options)

	app.OnActivate(handleActivate)
	app.OnDeactivate(handleDeactivate)
	app.HandleHTTP("GET", "/status", handleStatus)
	app.HandleHTTP("GET", "/config", handleConfig)
	app.HandleHTTP("POST", "/check", handleCheck)
	app.HandleHTTP("POST", "/acknowledge", handleAcknowledge)

	for _, eventType := range []string{
		"deployment.finished", "deployment.failed", "attention.raised", "attention.resolved",
		"agent.offline", "agent.online", "operation.updated",
	} {
		app.OnEvent(eventType, handleEvent)
	}

	app.OnSchedule("health-check", handleSchedule)

	return app
}

func handleActivate(c *plugin.Context, lifecycle plugin.Lifecycle) error {
	if _, found, err := c.Storage().Get(countersKey); err != nil {
		return err
	} else if !found {
		if err := saveCounters(c, counters{}); err != nil {
			return err
		}
	}

	return c.Log().Info("operations " + lifecycle.Event + " for workspace " + c.Invocation.WorkspaceID)
}

func handleDeactivate(c *plugin.Context, lifecycle plugin.Lifecycle) error {
	return c.Log().Info("operations " + lifecycle.Event + " for workspace " + c.Invocation.WorkspaceID)
}

func handleEvent(c *plugin.Context, event plugin.Event) error {
	var details struct {
		Type       string `json:"type"`
		ResourceID string `json:"resourceId"`
		State      string `json:"state"`
		Time       string `json:"time"`
		At         string `json:"at"`
	}

	if len(event.Data) > 0 {
		_ = json.Unmarshal(event.Data, &details)
	}

	at := details.Time
	if at == "" {
		at = details.At
	}

	if at == "" {
		at = time.Now().UTC().Format(time.RFC3339)
	}

	alert := isAlert(event.Type)
	record := eventRecord{
		Type:     event.Type,
		Resource: details.ResourceID,
		State:    details.State,
		At:       at,
		Alert:    alert,
	}

	events, err := loadEvents(c)
	if err != nil {
		return err
	}

	events = append([]eventRecord{record}, events...)
	if len(events) > maxEvents {
		events = events[:maxEvents]
	}

	if err := saveJSON(c, eventsKey, events); err != nil {
		return err
	}

	current, err := loadCounters(c)
	if err != nil {
		return err
	}

	current.Events++
	if alert {
		current.Alerts++
	}

	if err := saveCounters(c, current); err != nil {
		return err
	}

	if alert {
		return c.Log().Warn("operations recorded alerting event " + event.Type)
	}

	return c.Log().Info("operations recorded event " + event.Type)
}

func handleSchedule(c *plugin.Context, _ plugin.Schedule) error {
	_, err := runCheck(c)

	return err
}

func handleStatus(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	view, err := loadStatus(c)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	return writeJSON(http.StatusOK, view), nil
}

func handleConfig(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	_, hasToken, err := c.Secrets().Get("apiToken")
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	return writeJSON(http.StatusOK, map[string]any{
		"statusURL":          setting(c, "statusURL", "https://status.example.com/api/health"),
		"apiTokenConfigured": hasToken,
		"alertOnDeployments": settingBool(c, "alertOnDeployments", true),
	}), nil
}

func handleCheck(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	record, err := runCheck(c)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	return writeJSON(http.StatusOK, record), nil
}

func handleAcknowledge(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
	current, err := loadCounters(c)
	if err != nil {
		return plugin.HTTPResponse{}, err
	}

	current.Alerts = 0
	if err := saveCounters(c, current); err != nil {
		return plugin.HTTPResponse{}, err
	}

	_ = c.Log().Info("operations alerts acknowledged")

	return writeJSON(http.StatusOK, current), nil
}

func runCheck(c *plugin.Context) (checkRecord, error) {
	target := setting(c, "statusURL", "https://status.example.com/api/health")
	token, found, err := c.Secrets().Get("apiToken")
	if err != nil {
		return checkRecord{}, err
	}

	headers := map[string][]string{
		"Accept":     {"application/json"},
		"User-Agent": {"vontask-runtime-operations-example/1.0"},
	}
	if found && token != "" {
		headers["Authorization"] = []string{"Bearer " + token}
	}

	response, fetchErr := c.HTTP().Fetch(plugin.FetchRequest{Method: http.MethodGet, URL: target, Headers: headers})

	current, err := loadCounters(c)
	if err != nil {
		return checkRecord{}, err
	}

	current.Checks++
	record := checkRecord{
		Check:     current.Checks,
		URL:       target,
		TokenUsed: found && token != "",
		At:        time.Now().UTC().Format(time.RFC3339),
	}

	if fetchErr != nil {
		current.FailedChecks++
		record.Summary = truncate(fetchErr.Error(), maxSummaryBytes)
		if err := saveCounters(c, current); err != nil {
			return checkRecord{}, err
		}

		if err := saveJSON(c, checkKey, record); err != nil {
			return checkRecord{}, err
		}

		_ = c.Log().Warn("operations health check failed before a response")

		return record, fetchErr
	}

	record.Status = response.Status
	record.OK = response.Status >= 200 && response.Status < 300
	record.Summary = "HTTP " + strconv.Itoa(response.Status) + " in " + strconv.Itoa(len(response.Body)) + " bytes"

	if !record.OK {
		current.FailedChecks++
	}

	if err := saveCounters(c, current); err != nil {
		return checkRecord{}, err
	}

	if err := saveJSON(c, checkKey, record); err != nil {
		return checkRecord{}, err
	}

	if !record.OK {
		_ = c.Log().Warn("operations health check answered with status " + strconv.Itoa(response.Status))

		return record, &plugin.Error{
			Code:    plugin.CodeUnavailable,
			Message: "the status endpoint answered with status " + strconv.Itoa(response.Status),
		}
	}

	_ = c.Log().Info("operations health check succeeded with status " + strconv.Itoa(response.Status))

	return record, nil
}

func loadStatus(c *plugin.Context) (statusView, error) {
	current, err := loadCounters(c)
	if err != nil {
		return statusView{}, err
	}

	events, err := loadEvents(c)
	if err != nil {
		return statusView{}, err
	}

	view := statusView{
		Counters: current,
		Events:   events,
		URL:      setting(c, "statusURL", "https://status.example.com/api/health"),
	}

	raw, found, err := c.Storage().Get(checkKey)
	if err != nil {
		return statusView{}, err
	}

	if found {
		var record checkRecord
		if err := json.Unmarshal(raw, &record); err == nil {
			view.Check = &record
		}
	}

	return view, nil
}

func loadCounters(c *plugin.Context) (counters, error) {
	var current counters
	raw, found, err := c.Storage().Get(countersKey)
	if err != nil || !found {
		return current, err
	}

	if err := json.Unmarshal(raw, &current); err != nil {
		return counters{}, nil
	}

	return current, nil
}

func saveCounters(c *plugin.Context, current counters) error {
	return saveJSON(c, countersKey, current)
}

func loadEvents(c *plugin.Context) ([]eventRecord, error) {
	raw, found, err := c.Storage().Get(eventsKey)
	if err != nil || !found {
		return []eventRecord{}, err
	}

	var events []eventRecord
	if err := json.Unmarshal(raw, &events); err != nil {
		return []eventRecord{}, nil
	}

	if events == nil {
		events = []eventRecord{}
	}

	return events, nil
}

func saveJSON(c *plugin.Context, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}

	return c.Storage().Put(key, encoded)
}

func isAlert(eventType string) bool {
	if eventType == "deployment.failed" || eventType == "attention.raised" || eventType == "agent.offline" {
		return true
	}

	if strings.HasPrefix(eventType, "attention.") {
		return eventType != "attention.resolved"
	}

	return false
}

func setting(c *plugin.Context, name, fallback string) string {
	if value := strings.TrimSpace(c.Invocation.Settings[name]); value != "" {
		return value
	}

	return fallback
}

func settingBool(c *plugin.Context, name string, fallback bool) bool {
	value := strings.TrimSpace(c.Invocation.Settings[name])
	if value == "" {
		return fallback
	}

	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}

	return parsed
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}

	return strings.ToValidUTF8(value[:limit], "")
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
