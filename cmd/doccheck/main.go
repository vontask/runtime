// Command doccheck validates the example fences in the public documentation against the OpenAPI document.
//
// A fence marked `api` holds an HTTP request: a request line, optional headers, a blank line, and an optional JSON
// body. A fence marked `runtime-config` holds YAML or JSON validated against the PatchDocument schema.
//
// Fences whose info string ends in `patch-base` and `patch-result` hold a document before and after the patches between
// them, which are applied with the product's own code. The landing page's example is checked in the same way.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"go.yaml.in/yaml/v3"
)

var fencePattern = regexp.MustCompile("^```(runtime-config|api)\\s*$")

type fence struct {
	file    string
	line    int
	kind    string
	content string
}

type problem struct {
	file string
	line int
	text string
}

func main() {
	openapiPath := flag.String("openapi", "api/openapi.yaml", "OpenAPI document")
	root := flag.String("root", "docs/src/content/docs", "documentation content directory")
	sample := flag.String("sample", "docs/src/sample", "directory with the landing page's patch example")
	flag.Parse()

	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromFile(*openapiPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "doccheck:", err)
		os.Exit(1)
	}

	if err := doc.Validate(loader.Context); err != nil {
		fmt.Fprintln(os.Stderr, "doccheck: OpenAPI document is invalid:", err)
		os.Exit(1)
	}

	fences, err := collectFences(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "doccheck:", err)
		os.Exit(1)
	}

	var problems []problem
	for _, item := range fences {
		var err error
		switch item.kind {
		case "api":
			err = checkAPIRequest(doc, item.content)
		case "runtime-config":
			err = checkConfiguration(doc, item.content)
		}

		if err != nil {
			problems = append(problems, problem{file: item.file, line: item.line, text: err.Error()})
		}
	}

	examples, failures, err := checkPatches(*root, *sample)
	if err != nil {
		fmt.Fprintln(os.Stderr, "doccheck:", err)
		os.Exit(1)
	}

	problems = append(problems, failures...)

	if len(problems) > 0 {
		for _, item := range problems {
			fmt.Fprintf(os.Stderr, "%s:%d: %s\n", item.file, item.line, item.text)
		}

		os.Exit(1)
	}

	fmt.Printf(
		"Checked %d example fences against the OpenAPI document and applied %d patches.\n", len(fences), examples,
	)
}

func collectFences(root string) ([]fence, error) {
	var fences []fence

	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if entry.IsDir() {
			if entry.Name() == "cli" && strings.HasSuffix(filepath.ToSlash(path), "reference/cli") {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(path, ".md") && !strings.HasSuffix(path, ".mdx") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		for index := 0; index < len(lines); index++ {
			match := fencePattern.FindStringSubmatch(lines[index])
			if match == nil {
				continue
			}

			start := index
			var content []string
			index++
			for index < len(lines) && !strings.HasPrefix(lines[index], "```") {
				content = append(content, lines[index])
				index++
			}

			fences = append(fences, fence{
				file:    path,
				line:    start + 1,
				kind:    match[1],
				content: strings.Join(content, "\n"),
			})
		}

		return nil
	})

	return fences, err
}

func checkConfiguration(doc *openapi3.T, content string) error {
	var raw any
	if err := yaml.Unmarshal([]byte(content), &raw); err != nil {
		return fmt.Errorf("runtime-config fence is not valid YAML: %w", err)
	}

	encoded, err := json.Marshal(raw)
	if err != nil {
		return fmt.Errorf("runtime-config fence cannot be represented as JSON: %w", err)
	}

	var value any
	if err := json.Unmarshal(encoded, &value); err != nil {
		return fmt.Errorf("runtime-config fence is not valid JSON: %w", err)
	}

	if doc.Components == nil || doc.Components.Schemas["PatchDocument"] == nil {
		return errors.New("the OpenAPI document has no PatchDocument schema")
	}

	if err := doc.Components.Schemas["PatchDocument"].Value.VisitJSON(value); err != nil {
		return fmt.Errorf("runtime-config fence does not match PatchDocument: %w", err)
	}

	return nil
}

func checkAPIRequest(doc *openapi3.T, content string) error {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return errors.New("api fence is empty")
	}

	requestLine := strings.Fields(lines[0])
	if len(requestLine) != 2 {
		return errors.New("api fence must begin with a method and a path, such as GET /api/v1/version")
	}

	method := strings.ToLower(requestLine[0])
	target, err := url.Parse(requestLine[1])
	if err != nil {
		return fmt.Errorf("api fence has an invalid path: %w", err)
	}

	path := strings.TrimPrefix(target.Path, "/api/v1")
	if path == target.Path {
		return fmt.Errorf("api fence path %q must begin with /api/v1", target.Path)
	}

	item := doc.Paths.Find(path)
	if item == nil {
		return fmt.Errorf("api fence path %q is not in the OpenAPI document", target.Path)
	}

	operation := operationFor(item, method)
	if operation == nil {
		return fmt.Errorf("api fence method %s is not defined for %s", strings.ToUpper(method), target.Path)
	}

	if err := checkParameters(item, operation, target, path); err != nil {
		return err
	}

	body, contentType, err := splitBody(lines[1:])
	if err != nil {
		return err
	}

	if body == nil {
		return nil
	}

	if operation.RequestBody == nil || operation.RequestBody.Value == nil {
		return fmt.Errorf("api fence sends a body to %s %s, which accepts none", strings.ToUpper(method), target.Path)
	}

	media := operation.RequestBody.Value.Content.Get(contentType)
	if media == nil {
		media = operation.RequestBody.Value.Content.Get("application/json")
	}

	if media == nil || media.Schema == nil {
		return fmt.Errorf("api fence sends %s, which %s %s does not accept", contentType, strings.ToUpper(method), target.Path)
	}

	if err := media.Schema.Value.VisitJSON(body); err != nil {
		return fmt.Errorf("api fence body does not match the request schema: %w", err)
	}

	return nil
}

func operationFor(item *openapi3.PathItem, method string) *openapi3.Operation {
	switch method {
	case "get":
		return item.Get
	case "post":
		return item.Post
	case "put":
		return item.Put
	case "patch":
		return item.Patch
	case "delete":
		return item.Delete
	case "head":
		return item.Head
	case "options":
		return item.Options
	default:
		return nil
	}
}

var pathParameterPattern = regexp.MustCompile(`\{([^}]+)\}`)

func checkParameters(item *openapi3.PathItem, operation *openapi3.Operation, target *url.URL, path string) error {
	allowed := map[string]bool{}
	declaredPath := map[string]bool{}

	collect := func(parameters openapi3.Parameters) {
		for _, reference := range parameters {
			if reference == nil || reference.Value == nil {
				continue
			}

			parameter := reference.Value
			if parameter.In == "query" || parameter.In == "header" {
				allowed[strings.ToLower(parameter.Name)] = true
			}

			if parameter.In == "path" {
				declaredPath[parameter.Name] = true
			}
		}
	}

	collect(item.Parameters)
	collect(operation.Parameters)

	for _, match := range pathParameterPattern.FindAllStringSubmatch(path, -1) {
		if !declaredPath[match[1]] {
			return fmt.Errorf("api fence path parameter {%s} is not declared for this operation", match[1])
		}
	}

	for key := range target.Query() {
		if !allowed[strings.ToLower(key)] {
			return fmt.Errorf("api fence query parameter %q is not declared for this operation", key)
		}
	}

	return nil
}

func splitBody(lines []string) (any, string, error) {
	contentType := "application/json"
	index := 0

	for ; index < len(lines); index++ {
		line := strings.TrimSpace(lines[index])
		if line == "" {
			break
		}

		name, value, found := strings.Cut(line, ":")
		if !found {
			return nil, "", fmt.Errorf("api fence header %q must be Name: value", line)
		}

		if strings.EqualFold(strings.TrimSpace(name), "content-type") {
			contentType = strings.TrimSpace(value)
		}
	}

	if index >= len(lines) {
		return nil, contentType, nil
	}

	rest := strings.TrimSpace(strings.Join(lines[index+1:], "\n"))
	if rest == "" {
		return nil, contentType, nil
	}

	var value any
	if err := json.Unmarshal([]byte(rest), &value); err != nil {
		return nil, "", fmt.Errorf("api fence body is not valid JSON: %w", err)
	}

	return value, contentType, nil
}
