package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// HTTPHandler handles an HTTP invocation.
type HTTPHandler func(c *Context, request HTTPRequest) (HTTPResponse, error)

// EventHandler handles an event invocation.
type EventHandler func(c *Context, event Event) error

// ScheduleHandler handles a schedule invocation.
type ScheduleHandler func(c *Context, schedule Schedule) error

// LifecycleHandler handles an activation or deactivation invocation.
type LifecycleHandler func(c *Context, lifecycle Lifecycle) error

// Options configures a new App. Host is optional outside a WASI guest; pass a
// FakeHost in native tests.
type Options struct {
	Host Host
}

// App holds a plugin's handlers and dispatches ABI requests to them. It is
// safe for concurrent use after registration.
type App struct {
	host Host

	mu         sync.RWMutex
	routes     []route
	events     map[string]EventHandler
	schedules  map[string]ScheduleHandler
	lifecycles map[string]LifecycleHandler
}

type route struct {
	method   string
	segments []string
	handler  HTTPHandler
}

var (
	activeMu  sync.RWMutex
	activeApp *App
)

// RunApp registers the application that the WASI guest exports serve. Call it
// from an init function in the guest before serving requests.
func RunApp(app *App) {
	activeMu.Lock()
	activeApp = app
	activeMu.Unlock()
}

func currentApp() *App {
	activeMu.RLock()
	defer activeMu.RUnlock()

	return activeApp
}

// NewApp creates an application with no handlers registered.
func NewApp(options Options) *App {
	host := options.Host
	if host == nil {
		host = defaultHost()
	}

	return &App{
		host:       host,
		events:     make(map[string]EventHandler),
		schedules:  make(map[string]ScheduleHandler),
		lifecycles: make(map[string]LifecycleHandler),
	}
}

// HandleHTTP registers a handler for an HTTP method and path pattern. A
// pattern segment written as {name} captures that path segment in
// request.Params, and "*" as the method matches every method.
func (a *App) HandleHTTP(method, pattern string, handler HTTPHandler) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = "*"
	}

	if !strings.HasPrefix(pattern, "/") {
		pattern = "/" + pattern
	}

	segments := splitPath(pattern)

	a.mu.Lock()
	a.routes = append(a.routes, route{method: method, segments: segments, handler: handler})
	a.mu.Unlock()
}

// OnEvent registers a handler for one event type.
func (a *App) OnEvent(eventType string, handler EventHandler) {
	a.mu.Lock()
	a.events[eventType] = handler
	a.mu.Unlock()
}

// OnSchedule registers a handler for a named schedule.
func (a *App) OnSchedule(name string, handler ScheduleHandler) {
	a.mu.Lock()
	a.schedules[name] = handler
	a.mu.Unlock()
}

// OnLifecycle registers a handler for one lifecycle event.
func (a *App) OnLifecycle(event string, handler LifecycleHandler) {
	a.mu.Lock()
	a.lifecycles[event] = handler
	a.mu.Unlock()
}

// OnActivate registers the activation lifecycle handler.
func (a *App) OnActivate(handler LifecycleHandler) {
	a.OnLifecycle(LifecycleActivate, handler)
}

// OnDeactivate registers the deactivation lifecycle handler.
func (a *App) OnDeactivate(handler LifecycleHandler) {
	a.OnLifecycle(LifecycleDeactivate, handler)
}

// HandleRequest dispatches one ABI request and always returns a well-formed
// response. Handler panics are recovered into an internal error response.
func (a *App) HandleRequest(ctx context.Context, request Request) Response {
	if ctx == nil {
		ctx = context.Background()
	}

	invocation := &Context{
		Context:    ctx,
		Invocation: request.Context,
		host:       a.host,
	}

	switch request.Type {
	case TypeHTTP:
		return a.handleHTTP(invocation, request.Payload)
	case TypeEvent:
		return a.handleEvent(invocation, request.Payload)
	case TypeSchedule:
		return a.handleSchedule(invocation, request.Payload)
	case TypeLifecycle:
		return a.handleLifecycle(invocation, request.Payload)
	default:
		return errorResponse(&Error{Code: CodeInvalidRequest, Message: fmt.Sprintf("unknown request type %q", request.Type)})
	}
}

func (a *App) handleHTTP(c *Context, payload json.RawMessage) Response {
	var request HTTPRequest
	if err := decodePayload(payload, &request); err != nil {
		return errorResponse(&Error{Code: CodeInvalidRequest, Message: "invalid http payload"})
	}

	segments := splitPath(request.Path)
	a.mu.RLock()
	handler, params, allowed := a.matchRoute(request.Method, segments)
	a.mu.RUnlock()

	if handler == nil {
		status := 404
		response := HTTPResponse{Status: status, Body: []byte("not found")}
		if len(allowed) > 0 {
			response.Status = 405
			response.Body = []byte("method not allowed")
			response.Headers = map[string][]string{"Allow": {strings.Join(allowed, ", ")}}
		}

		return marshalResponse(response)
	}

	request.Params = params
	response, err := runHTTP(handler, c, request)
	if err != nil {
		return errorResponse(err)
	}

	if response.Status == 0 {
		response.Status = 200
	}

	return marshalResponse(response)
}

func (a *App) matchRoute(method string, segments []string) (HTTPHandler, map[string]string, []string) {
	method = strings.ToUpper(method)
	var allowed []string
	pathMatched := false

	for _, candidate := range a.routes {
		params, ok := matchSegments(candidate.segments, segments)
		if !ok {
			continue
		}

		pathMatched = true
		if candidate.method != "*" && candidate.method != method {
			allowed = append(allowed, candidate.method)
			continue
		}

		return candidate.handler, params, nil
	}

	if !pathMatched {
		return nil, nil, nil
	}

	sort.Strings(allowed)

	return nil, nil, allowed
}

func matchSegments(pattern, path []string) (map[string]string, bool) {
	if len(pattern) != len(path) {
		return nil, false
	}

	var params map[string]string
	for i, segment := range pattern {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") && len(segment) > 2 {
			if params == nil {
				params = make(map[string]string)
			}

			params[segment[1:len(segment)-1]] = path[i]
			continue
		}

		if segment != path[i] {
			return nil, false
		}
	}

	return params, true
}

func (a *App) handleEvent(c *Context, payload json.RawMessage) Response {
	var event Event
	if err := decodePayload(payload, &event); err != nil {
		return errorResponse(&Error{Code: CodeInvalidRequest, Message: "invalid event payload"})
	}

	a.mu.RLock()
	handler := a.events[event.Type]
	a.mu.RUnlock()

	if handler == nil {
		return errorResponse(&Error{Code: CodeNotFound, Message: fmt.Sprintf("no handler for event %q", event.Type)})
	}

	if err := runVoid(func() error { return handler(c, event) }); err != nil {
		return errorResponse(err)
	}

	return nullResponse()
}

func (a *App) handleSchedule(c *Context, payload json.RawMessage) Response {
	var schedule Schedule
	if err := decodePayload(payload, &schedule); err != nil {
		return errorResponse(&Error{Code: CodeInvalidRequest, Message: "invalid schedule payload"})
	}

	name := schedule.Name
	if name == "" {
		name = schedule.ID
	}

	a.mu.RLock()
	handler := a.schedules[name]
	a.mu.RUnlock()

	if handler == nil {
		return errorResponse(&Error{Code: CodeNotFound, Message: fmt.Sprintf("no handler for schedule %q", name)})
	}

	if err := runVoid(func() error { return handler(c, schedule) }); err != nil {
		return errorResponse(err)
	}

	return nullResponse()
}

func (a *App) handleLifecycle(c *Context, payload json.RawMessage) Response {
	var lifecycle Lifecycle
	if err := decodePayload(payload, &lifecycle); err != nil {
		return errorResponse(&Error{Code: CodeInvalidRequest, Message: "invalid lifecycle payload"})
	}

	a.mu.RLock()
	handler := a.lifecycles[lifecycle.Event]
	a.mu.RUnlock()

	if handler == nil {
		return nullResponse()
	}

	if err := runVoid(func() error { return handler(c, lifecycle) }); err != nil {
		return errorResponse(err)
	}

	return nullResponse()
}

func decodePayload(payload json.RawMessage, target any) error {
	if len(payload) == 0 {
		payload = json.RawMessage("null")
	}

	return json.Unmarshal(payload, target)
}

func splitPath(path string) []string {
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}

	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func runHTTP(handler HTTPHandler, c *Context, request HTTPRequest) (response HTTPResponse, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("plugin handler panicked: %v", recovered)
		}
	}()

	return handler(c, request)
}

func runVoid(handler func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("plugin handler panicked: %v", recovered)
		}
	}()

	return handler()
}

func marshalResponse(value any) Response {
	data, err := json.Marshal(value)
	if err != nil {
		return errorResponse(&Error{Code: CodeInternal, Message: "cannot encode result"})
	}

	return Response{Result: data}
}

func nullResponse() Response {
	return Response{Result: json.RawMessage("null")}
}

func errorResponse(err error) Response {
	var coded *Error
	if errors.As(err, &coded) {
		code := coded.Code
		if code == "" {
			code = CodeInternal
		}

		return Response{Error: &Error{Code: code, Message: coded.Message}}
	}

	return Response{Error: &Error{Code: CodeInternal, Message: err.Error()}}
}
