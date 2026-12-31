package sdk

import (
	"errors"
	"iter"
)

// ErrCursor ends an iteration whose server returned the same page again.
var ErrCursor = errors.New("the server repeated a page cursor")

// Paginate returns every item of a list with pages. It calls fetch with a nil cursor first and then with the cursor
// that the previous call returned, and only when the loop needs another page. A failure is the last thing it yields.
//
//	scopes := sdk.Paginate(func(cursor *string) ([]api.Scope, *string, error) {
//		page, err := client.ListScopesWithResponse(ctx, workspace, &api.ListScopesParams{Cursor: cursor})
//
//		if err != nil {
//			return nil, nil, err
//		}
//
//		return page.JSON200.Items, page.JSON200.NextCursor, nil
//	})
//
//	for scope, err := range scopes {
func Paginate[Item any](fetch func(cursor *string) ([]Item, *string, error)) iter.Seq2[Item, error] {
	return func(yield func(Item, error) bool) {
		var cursor *string
		var none Item

		for {
			items, next, err := fetch(cursor)

			if err != nil {
				yield(none, err)

				return
			}

			for _, item := range items {
				if !yield(item, nil) {
					return
				}
			}

			if next == nil || *next == "" {
				return
			}

			if cursor != nil && *cursor == *next {
				yield(none, ErrCursor)

				return
			}

			cursor = next
		}
	}
}
