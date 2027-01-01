package remote

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
)

// webLink speaks the smart HTTP protocol, which takes one request for each half of the conversation.
type webLink struct {
	ctx context.Context

	client *http.Client

	target Target

	service string

	open io.Closer
}

func (link *webLink) advertise() (io.Reader, error) {
	return link.send(http.MethodGet, "/info/refs?service="+link.service, nil, "advertisement")
}

func (link *webLink) exchange(body []byte) (io.Reader, error) {
	return link.send(http.MethodPost, "/"+link.service, body, "result")
}

func (link *webLink) send(method string, path string, body []byte, kind string) (io.Reader, error) {
	_ = link.Close()

	address := strings.TrimSuffix(link.target.Address.Text, "/") + path
	request, err := http.NewRequestWithContext(link.ctx, method, address, bytes.NewReader(body))

	if err != nil {
		return nil, fail(CodeUnreachable)
	}

	credential := link.target.Credential

	request.SetBasicAuth(credential.Username, credential.Token)

	// Some hosts answer only programs that look like Git.
	request.Header.Set("User-Agent", "git/2 ("+agentName+")")

	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/x-"+link.service+"-request")
		request.Header.Set("Accept", "application/x-"+link.service+"-result")
	}

	//nolint:bodyclose // The link closes it before the next request and when it ends.
	response, err := link.client.Do(request)

	if err != nil {
		return nil, explain(link.ctx, err, CodeUnreachable)
	}

	link.open = response.Body

	if code := link.grade(response.StatusCode); code != "" {
		return nil, fail(code)
	}

	// Anything else is a web page or the older protocol, which sends files one by one.
	if response.Header.Get("Content-Type") != "application/x-"+link.service+"-"+kind {
		return nil, fail(CodeProtocol)
	}

	if method == http.MethodGet {
		return io.LimitReader(response.Body, advertiseLimit), nil
	}

	return response.Body, nil
}

func (link *webLink) grade(status int) string {
	switch {
	case status == http.StatusOK:
		return ""
	case status >= 300 && status < 400:
		return CodeRedirected
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return CodeAccess
	case status == http.StatusNotFound || status == http.StatusGone:
		return CodeRepository
	case status == http.StatusRequestEntityTooLarge && link.service == servicePush:
		return CodePush
	case status >= 500:
		return CodeUnreachable
	default:
		return CodeProtocol
	}
}

func (link *webLink) judge(err error) error {
	return err
}

func (link *webLink) Close() error {
	if link.open == nil {
		return nil
	}

	err := link.open.Close()

	link.open = nil

	return err
}
