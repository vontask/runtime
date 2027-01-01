package explorer

import (
	"fmt"
	"net/http"
	"strings"
)

// Match finds the operation whose method and path template accept target. The
// target is a path with an optional query string, such as
// "/workspaces/abc/instances?limit=10". It returns a Fault with code not_found
// when no operation matches.
func (catalogue *Catalogue) Match(method string, target string) (*Operation, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" || method == http.MethodTrace || method == http.MethodConnect {
		return nil, &Fault{Code: "not_found", Message: "No operation matches that method and path."}
	}

	pathPart, _, _ := strings.Cut(target, "?")
	if pathPart == "" || pathPart[0] != '/' {
		return nil, &Fault{Code: "not_found", Message: "No operation matches that method and path."}
	}

	segments := splitPath(pathPart)

	for _, operation := range catalogue.operations {
		if operation.Method != method {
			continue
		}

		if templateMatches(operation.Path, segments) {
			return operation, nil
		}
	}

	return nil, &Fault{
		Code:    "not_found",
		Message: fmt.Sprintf("The API has no %s operation at that path.", method),
	}
}

func splitPath(value string) []string {
	trimmed := strings.Trim(value, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

// HasParameter reports whether the operation declares a parameter with the given name.
func (operation *Operation) HasParameter(name string) bool {
	return operation.parameter(name) != nil
}

func templateMatches(template string, path []string) bool {
	parts := splitPath(template)
	if len(parts) != len(path) {
		return false
	}

	for index, part := range parts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") && len(part) > 2 {
			if path[index] == "" {
				return false
			}

			continue
		}

		if part != path[index] {
			return false
		}
	}

	return true
}
