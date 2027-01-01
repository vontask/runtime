package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const (
	exitSuccess         = 0
	exitInternal        = 1
	exitUsage           = 2
	exitUnauthenticated = 3
	exitForbidden       = 4
	exitMissing         = 5
	exitConflict        = 6
	exitFailed          = 7
	exitTimeout         = 8
	exitUnavailable     = 9
	exitInterrupted     = 130
)

// failure mirrors the API's error detail so that JSON mode reports local and server errors in one shape.
type failure struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	Request string         `json:"requestId,omitempty"`

	exit   int
	status int
}

func (fault *failure) Error() string {
	return fault.Message
}

func usage(message string) error {
	return &failure{Code: "usage", Message: message, exit: exitUsage}
}

func rejected(response *http.Response, body []byte) error {
	var envelope struct {
		Error failure `json:"error"`
	}

	fault := &envelope.Error

	if json.Unmarshal(body, &envelope) != nil || fault.Code == "" {
		fault = &failure{
			Code:    "unexpected_response",
			Message: "The server answered " + response.Status + ".",
		}

		if response.StatusCode == http.StatusRequestEntityTooLarge {
			fault.Message = "A proxy in front of Runtime refused the request as too large. The operator can set " +
				"RUNTIME_TRANSFER_REQUEST_BYTES to the proxy's limit. Start the transfer again afterwards."
		}
	}

	fault.status = response.StatusCode
	fault.exit = exitFor(response.StatusCode)

	return fault
}

func exitFor(status int) int {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return exitUsage
	case http.StatusUnauthorized:
		return exitUnauthenticated
	case http.StatusForbidden:
		return exitForbidden
	case http.StatusNotFound:
		return exitMissing
	case http.StatusConflict, http.StatusPreconditionFailed:
		return exitConflict
	case http.StatusRequestTimeout:
		return exitTimeout
	case http.StatusTooManyRequests:
		return exitUnavailable
	}

	if status >= http.StatusInternalServerError {
		return exitUnavailable
	}

	return exitInternal
}

func (cli *console) classify(err error) *failure {
	var fault *failure
	var network net.Error
	var address *url.Error

	switch {
	case errors.Is(err, context.Canceled):
		return &failure{Code: "interrupted", Message: "Interrupted.", exit: exitInterrupted}
	case errors.Is(err, context.DeadlineExceeded):
		return &failure{
			Code: "timeout", Message: "The command timed out, but work the server accepted continues.", exit: exitTimeout,
		}
	case errors.As(err, &fault):
		return fault
	case errors.As(err, &address), errors.As(err, &network):
		message := "Could not reach the server: " + err.Error()

		return &failure{Code: "unavailable", Message: message, exit: exitUnavailable}
	case !cli.started:
		return &failure{Code: "usage", Message: err.Error(), exit: exitUsage}
	default:
		return &failure{Code: "failed", Message: err.Error(), exit: exitInternal}
	}
}

func (cli *console) report(err error) int {
	fault := cli.classify(err)

	var text string

	if cli.flags.format == formatJSON {
		content, encoding := json.Marshal(map[string]*failure{"error": fault})

		if encoding != nil {
			content = []byte(`{"error":{"code":"failed","message":"The error could not be encoded."}}`)
		}

		text = string(content)
	} else {
		text = "Error: " + printable(fault.Message)

		if findings := fault.undecided(); len(findings) > 0 {
			var table strings.Builder

			_ = cli.tabulate(&table, findings)

			text += "\n" + strings.TrimSuffix(table.String(), "\n")
		} else if len(fault.Details) != 0 {
			if content, encoding := json.Marshal(fault.Details); encoding == nil {
				text += "\nDetails: " + string(content)
			}
		}

		if fault.Request != "" {
			text += "\nRequest ID: " + printable(fault.Request)
		}
	}

	fmt.Fprintln(cli.streams.Errors, cli.redact(text))

	return fault.exit
}

func (cli *console) redact(text string) string {
	for _, value := range cli.sensitive {
		if value == "" {
			continue
		}

		text = strings.ReplaceAll(text, value, "[redacted]")

		if quoted, err := json.Marshal(value); err == nil {
			text = strings.ReplaceAll(text, string(quoted[1:len(quoted)-1]), "[redacted]")
		}
	}

	return text
}
