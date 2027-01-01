package outbound

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Request is one arbitrary-method request through the guarded client. Allow,
// when set, is consulted for the initial address and for every redirect so a
// caller can enforce its own destination policy on top of the public-address
// policy. Body is sent exactly as given.
type Request struct {
	Method  string
	URL     string
	Headers map[string][]string
	Body    []byte
	Allow   func(*url.URL) error
}

// Do performs a bounded-method request through the same guarded transport as Get. It refuses internal and reserved
// addresses on the initial address, on name resolution and on every redirect. The caller closes the response body.
func (client *Client) Do(ctx context.Context, input Request) (*http.Response, *url.URL, error) {
	address, err := client.Check(input.URL)

	if err != nil {
		return nil, nil, err
	}

	if input.Allow != nil {
		if err := input.Allow(address); err != nil {
			return nil, nil, err
		}
	}

	method := strings.ToUpper(strings.TrimSpace(input.Method))
	if method == "" {
		method = http.MethodGet
	}

	var body *bytes.Reader
	if len(input.Body) > 0 {
		body = bytes.NewReader(input.Body)
	} else {
		body = bytes.NewReader(nil)
	}

	request, err := http.NewRequestWithContext(ctx, method, address.String(), body)

	if err != nil {
		return nil, nil, refusal(CodeInvalid, "The address is not a valid URL.")
	}

	request.Header = make(http.Header)
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", "*/*")

	for name, values := range input.Headers {
		switch strings.ToLower(name) {
		case "host", "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
			"te", "trailer", "transfer-encoding", "upgrade", "content-length", "user-agent", "accept":
			continue
		}

		for _, value := range values {
			if strings.ContainsAny(value, "\r\n") {
				return nil, nil, refusal(CodeInvalid, "A header contains an invalid character.")
			}

			request.Header.Add(name, value)
		}
	}

	follow := &http.Client{
		Transport: client.http.Transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) > MaxRedirects {
				return refusal(CodeRedirect, "The source redirected more than 5 times.")
			}

			checked, err := checkURL(next.URL.String(), client.permit)

			if err != nil {
				return err
			}

			if input.Allow != nil {
				if err := input.Allow(checked); err != nil {
					return err
				}
			}

			next.URL = checked
			next.Host = ""
			next.Header = make(http.Header)
			next.Header.Set("User-Agent", userAgent)
			next.Header.Set("Accept", "*/*")

			return nil
		},
	}

	response, err := follow.Do(request)

	if err != nil {
		var failure *Error
		if errors.As(err, &failure) {
			return nil, nil, failure
		}

		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}

		return nil, nil, classify(err)
	}

	return response, address, nil
}
