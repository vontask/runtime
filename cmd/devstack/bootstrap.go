package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	adminEmail    = "developer@vontask.localhost"
	workspaceSlug = "development"
	agentName     = "local-dev"
)

type account struct {
	setup    string
	password string
}

type session struct {
	client http.Client
	cookie *http.Cookie
}

type resource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type page struct {
	Items []resource `json:"items"`
	Next  string     `json:"nextCursor"`
}

// bootstrap creates whatever the development installation lacks through the public API. It returns an enrolment
// token, or an empty string when the local agent already holds an identity that the server knows.
func bootstrap(ctx context.Context, owner account, identified bool) (string, error) {
	current := &session{client: http.Client{Timeout: 30 * time.Second}}

	if err := current.authenticate(ctx, owner); err != nil {
		return "", err
	}

	workspace, found, err := current.find(ctx, "/workspaces", func(item resource) bool {
		return item.Slug == workspaceSlug
	})

	if err != nil {
		return "", err
	}

	if !found {
		body := map[string]string{"slug": workspaceSlug, "name": "Development"}

		if err := current.call(ctx, http.MethodPost, "/workspaces", body, &workspace); err != nil {
			return "", err
		}
	}

	prefix := "/workspaces/" + workspace.ID

	_, enrolled, err := current.find(ctx, prefix+"/agents", func(item resource) bool {
		return item.Name == agentName
	})

	if err != nil {
		return "", err
	}

	if identified && !enrolled {
		return "", errors.New("the database does not know the agent in .data/agent. Start again with the reset task")
	}

	if identified {
		return "", nil
	}

	var created struct {
		Token string `json:"token"`
	}

	body := map[string]string{"name": agentName}

	return created.Token, current.call(ctx, http.MethodPost, prefix+"/enrolments", body, &created)
}

func (s *session) authenticate(ctx context.Context, owner account) error {
	var state struct {
		Required bool `json:"required"`
	}

	if err := s.call(ctx, http.MethodGet, "/setup", nil, &state); err != nil {
		return err
	}

	body := map[string]string{"email": adminEmail, "password": owner.password}

	if !state.Required {
		return s.call(ctx, http.MethodPost, "/sessions", body, nil)
	}

	body["token"] = owner.setup
	body["name"] = "Developer"

	return s.call(ctx, http.MethodPost, "/setup", body, nil)
}

func (s *session) find(ctx context.Context, path string, match func(resource) bool) (resource, bool, error) {
	cursor := ""

	for {
		var listed page

		if err := s.call(ctx, http.MethodGet, path+"?limit=200&cursor="+cursor, nil, &listed); err != nil {
			return resource{}, false, err
		}

		for _, item := range listed.Items {
			if match(item) {
				return item, true, nil
			}
		}

		if listed.Next == "" {
			return resource{}, false, nil
		}

		cursor = url.QueryEscape(listed.Next)
	}
}

func (s *session) call(ctx context.Context, method, path string, body, result any) error {
	var payload io.Reader

	if body != nil {
		encoded, err := json.Marshal(body)

		if err != nil {
			return err
		}

		payload = bytes.NewReader(encoded)
	}

	request, err := http.NewRequestWithContext(ctx, method, serverURL+"/api/v1"+path, payload)

	if err != nil {
		return err
	}

	request.Header.Set("Origin", dashboardURL)

	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	if s.cookie != nil {
		request.AddCookie(s.cookie)
	}

	response, err := s.client.Do(request)

	if err != nil {
		return err
	}

	defer response.Body.Close()

	if response.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 4096))

		return fmt.Errorf("%s %s returned %s: %s", method, path, response.Status, detail)
	}

	for _, cookie := range response.Cookies() {
		s.cookie = cookie
	}

	if result == nil {
		return nil
	}

	return json.NewDecoder(response.Body).Decode(result)
}
