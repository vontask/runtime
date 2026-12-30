package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

const (
	pageSize      = 200
	responseLimit = 64 << 20
)

// record keeps the server's JSON beside the decoded value, so that JSON output preserves unknown properties.
type record[T any] struct {
	value T
	raw   json.RawMessage
}

type listing[T any] struct {
	items  []record[T]
	cursor string
}

type pager func(limit *int, cursor *string) (*http.Response, error)

func receive(response *http.Response, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}

	defer response.Body.Close()

	content, err := io.ReadAll(io.LimitReader(response.Body, responseLimit))

	if err != nil {
		return nil, fmt.Errorf("read the response: %w", err)
	}

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, rejected(response, content)
	}

	return content, nil
}

func discard(response *http.Response, err error) error {
	_, err = receive(response, err)

	return err
}

func decode[T any](content []byte) (record[T], error) {
	result := record[T]{raw: content}

	if err := json.Unmarshal(content, &result.value); err != nil {
		return result, fmt.Errorf("decode the response: %w", err)
	}

	return result, nil
}

func fetch[T any](response *http.Response, err error) (record[T], error) {
	content, err := receive(response, err)

	if err != nil {
		return record[T]{}, err
	}

	return decode[T](content)
}

// collect follows cursors until the listing ends or holds bound items. A zero bound means no limit.
func collect[T any](bound int, next pager) (listing[T], error) {
	var result listing[T]
	var cursor *string

	for {
		size := pageSize

		if bound > 0 {
			size = min(pageSize, bound-len(result.items))
		}

		page, err := fetch[struct {
			Items  []json.RawMessage `json:"items"`
			Cursor string            `json:"nextCursor"`
		}](next(&size, cursor))

		if err != nil {
			return result, err
		}

		for _, raw := range page.value.Items {
			item, err := decode[T](raw)

			if err != nil {
				return result, err
			}

			result.items = append(result.items, item)
		}

		following := page.value.Cursor

		if following == "" {
			return result, nil
		}

		if bound > 0 && len(result.items) >= bound {
			result.cursor = following

			return result, nil
		}

		if cursor != nil && *cursor == following {
			return result, errors.New("the server repeated a page cursor")
		}

		cursor = &following
	}
}

func all[T any](next pager) ([]record[T], error) {
	result, err := collect[T](0, next)

	return result.items, err
}
