package sessions

import (
	"errors"
	"net/http"
	"strings"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	codeEnded = "session_ended"

	codeLost = "session_lost"

	messageLimit = 500
)

// statuses lists the refusals that an agent may give. A message is passed on only with one of these.
var statuses = map[string]int{
	channel.CodeLimit: http.StatusTooManyRequests,
	codeEnded:         http.StatusConflict,

	"instance_busy":      http.StatusConflict,
	"instance_moving":    http.StatusConflict,
	"instance_importing": http.StatusConflict,
	"instance_stopped":   http.StatusConflict,
	"not_deployed":       http.StatusConflict,
	"unsupported":        http.StatusConflict,
	"volume_missing":     http.StatusNotFound,

	"file_not_found":  http.StatusNotFound,
	"file_changed":    http.StatusConflict,
	"file_exists":     http.StatusConflict,
	"path_managed":    http.StatusConflict,
	"path_kind":       http.StatusConflict,
	"path_invalid":    http.StatusUnprocessableEntity,
	"path_linked":     http.StatusUnprocessableEntity,
	"path_special":    http.StatusUnprocessableEntity,
	"file_too_large":  http.StatusUnprocessableEntity,
	"archive_invalid": http.StatusUnprocessableEntity,

	"mode_invalid":       http.StatusUnprocessableEntity,
	"filter_invalid":     http.StatusUnprocessableEntity,
	"secret_protected":   http.StatusForbidden,
	"path_protected":     http.StatusForbidden,
	"insufficient_space": http.StatusInsufficientStorage,

	"url_invalid":       http.StatusUnprocessableEntity,
	"url_scheme":        http.StatusUnprocessableEntity,
	"url_credentials":   http.StatusUnprocessableEntity,
	"address_forbidden": http.StatusUnprocessableEntity,
	"redirect_limit":    http.StatusUnprocessableEntity,
	"fetch_failed":      http.StatusBadGateway,
	"fetch_timeout":     http.StatusGatewayTimeout,
}

// translate turns the end of a stream into what the caller may be told.
func translate(err error) error {
	var known *fault.Error
	var reason *channel.Fault

	if errors.As(err, &known) {
		return err
	}

	if !errors.As(err, &reason) {
		return lost(err)
	}

	if status := statuses[reason.Code]; status != 0 {
		failure := fault.New(status, reason.Code, cleanMessage(reason.Message))

		if reason.Details != nil {
			failure = failure.Detailed(reason.Details)
		}

		return failure
	}

	switch reason.Code {
	case codeLost, "session_closed":
		return lost(err)
	case "session_stalled":
		return fault.Unavailable("session_stalled", "The transfer made no progress for too long and was stopped.", err)
	default:
		return &fault.Error{
			Status: http.StatusBadGateway, Code: "session_failed",
			Message: "The agent could not do this. Its log has the reason.", Cause: err,
		}
	}
}

func lost(cause error) error {
	return fault.Unavailable(
		codeLost, "The connection to the agent was lost. Check the current state before you repeat a change.", cause,
	)
}

func expired() error {
	return fault.Conflict(codeEnded, "The session reached its time limit. Open it again to continue.")
}

// cleanPath keeps a path whole, because a shortened one would name something else.
func cleanPath(path string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(path, "\x00", ""), "")
}

func cleanMessage(message string) string {
	message = cleanPath(message)

	if len(message) > messageLimit {
		message = strings.ToValidUTF8(message[:messageLimit], "")
	}

	return message
}
