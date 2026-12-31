package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/vontask/runtime/internal/patch"
)

var (
	documentPattern = regexp.MustCompile("^```(yaml|json|toml|properties) (patch-base|patch-result)\\s*$")

	codePattern = regexp.MustCompile("^```text patch-error\\s*$")
)

// example is a document that the patches following it on a page are applied to.
type example struct {
	format patch.Format

	content []byte

	failure error
}

// checkPatches applies every marked patch example and returns how many results it compared.
func checkPatches(root string, sample string) (int, []problem, error) {
	count, problems, err := checkSample(sample)
	if err != nil {
		return 0, nil, err
	}

	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}

		if extension := filepath.Ext(path); extension != ".md" && extension != ".mdx" {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		compared, failures := checkPage(path, strings.ReplaceAll(string(data), "\r\n", "\n"))
		count += compared
		problems = append(problems, failures...)

		return nil
	})

	return count, problems, err
}

func checkSample(directory string) (int, []problem, error) {
	var contents [3][]byte

	for index, name := range []string{"base.yaml", "patch.yaml", "result.yaml"} {
		data, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			return 0, nil, err
		}

		contents[index] = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	}

	page := fmt.Sprintf(
		"```yaml patch-base\n%s```\n```runtime-config\n%s```\n```yaml patch-result\n%s```\n",
		contents[0], contents[1], contents[2],
	)
	count, problems := checkPage(directory, page)

	return count, problems, nil
}

func checkPage(file string, page string) (int, []problem) {
	var (
		current  *example
		problems []problem
		count    int
	)

	report := func(line int, format string, values ...any) {
		problems = append(problems, problem{file: file, line: line, text: fmt.Sprintf(format, values...)})
	}
	lines := strings.Split(page, "\n")

	for index := 0; index < len(lines); index++ {
		header, start := lines[index], index+1
		if !strings.HasPrefix(header, "```") {
			continue
		}

		var body []string

		for index++; index < len(lines) && !strings.HasPrefix(lines[index], "```"); index++ {
			body = append(body, lines[index])
		}

		content := []byte(strings.Join(body, "\n") + "\n")

		if match := documentPattern.FindStringSubmatch(header); match != nil {
			if match[2] == "patch-base" {
				current = &example{format: patch.Format(match[1]), content: content}

				continue
			}

			count++

			switch {
			case current == nil:
				report(start, "a patch-result has no patch-base before it")
			case current.failure != nil:
				report(start, "the patch fails: %v", current.failure)
			case !bytes.Equal(bytes.TrimSpace(current.content), bytes.TrimSpace(content)):
				report(start, "the patch produces a different document:\n%s", current.content)
			}

			current = nil

			continue
		}

		if codePattern.MatchString(header) {
			count++

			if current == nil || current.failure == nil {
				report(start, "a patch-error needs a patch that fails")
			} else if !strings.Contains(current.failure.Error(), strings.TrimSpace(string(content))) {
				report(start, "the patch fails differently: %v", current.failure)
			}

			current = nil

			continue
		}

		if current != nil && fencePattern.MatchString(header) && current.failure == nil {
			current.content, current.failure = applyExample(current, content)
		}
	}

	return count, problems
}

func applyExample(base *example, content []byte) ([]byte, error) {
	var raw any

	if err := yaml.Unmarshal(content, &raw); err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}

	parsed, err := patch.ParsePatch(encoded)
	if err != nil {
		return nil, err
	}

	return patch.ApplyPatch(base.format, base.content, parsed)
}
