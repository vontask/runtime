package command

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/vontask/runtime/internal/client"
)

const (
	pointerSuffix = ".dvc"

	pointerLimit = 1 << 20

	configPath = ".dvc/config"
)

var (
	pointerDigest = regexp.MustCompile(`^[0-9a-f]{32}(\.dir)?$`)

	remoteSection = regexp.MustCompile(`^\['?remote "([^"]+)"'?\]$`)

	externalPath = regexp.MustCompile(`^([A-Za-z]:|[A-Za-z][A-Za-z0-9+.-]*://)`)
)

// tracked is one output of a pointer, without the scope and name that only the caller knows.
type tracked struct {
	path string

	digest string

	legacy bool

	size *int64

	problem client.DvcProblem
}

// checkout is what an import needs of one commit.
type checkout struct {
	commit string

	outputs []tracked

	// locks counts the files that record the outputs of pipelines, which are not imported.
	locks int
}

// pointerFile is the part of a .dvc file that matters here.
type pointerFile struct {
	Directory string `yaml:"wdir"`

	Outputs []struct {
		Path string `yaml:"path"`

		Digest string `yaml:"md5"`

		Hash string `yaml:"hash"`

		Size *int64 `yaml:"size"`

		Cache *bool `yaml:"cache"`

		Remote string `yaml:"remote"`

		Version string `yaml:"version_id"`

		Files []yaml.Node `yaml:"files"`

		Cloud yaml.Node `yaml:"cloud"`
	} `yaml:"outs"`
}

// remotes is what one DVC configuration says about where objects are. Addresses may hold credentials and are not kept.
type remotes struct {
	standard string

	// versioned holds the remotes that keep files under their own names.
	versioned map[string]bool
}

type blob struct {
	path string

	object string
}

// readCheckout reads the pointers of one commit through Git, so files that are not committed play no part.
func readCheckout(ctx context.Context, directory string, commit string, remote string) (checkout, error) {
	resolved, err := runGit(ctx, directory, nil, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}")

	if err != nil {
		return checkout{}, err
	}

	found := checkout{commit: strings.TrimSpace(string(resolved))}
	listing, err := runGit(ctx, directory, nil, "ls-tree", "-r", "-z", "--full-tree", found.commit)

	if err != nil {
		return checkout{}, err
	}

	var pointers, configs []blob

	for line := range strings.SplitSeq(string(listing), "\x00") {
		header, name, _ := strings.Cut(line, "\t")
		fields := strings.Fields(header)

		// Only regular files are pointers. A link could lead anywhere.
		if len(fields) != 3 || !strings.HasPrefix(fields[0], "100") {
			continue
		}

		item := blob{path: name, object: fields[2]}

		switch {
		case name == configPath || strings.HasSuffix(name, "/"+configPath):
			configs = append(configs, item)
		case path.Base(name) == "dvc.lock":
			found.locks++
		case strings.HasSuffix(name, pointerSuffix) && path.Base(name) != pointerSuffix:
			pointers = append(pointers, item)
		}
	}

	settings := map[string]remotes{}

	err = readBlobs(ctx, directory, configs, func(name string, content []byte) {
		settings[path.Dir(path.Dir(name))] = parseConfig(content)
	})

	if err != nil {
		return checkout{}, err
	}

	err = readBlobs(ctx, directory, pointers, func(name string, content []byte) {
		found.outputs = append(found.outputs, parsePointer(name, content, nearest(settings, name), remote)...)
	})

	return found, err
}

// runGit runs a command that only reads the repository.
func runGit(ctx context.Context, directory string, input io.Reader, arguments ...string) ([]byte, error) {
	var output, problems bytes.Buffer

	command := exec.CommandContext(ctx, "git", append([]string{"-C", directory}, arguments...)...)

	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	command.Stdin, command.Stdout, command.Stderr = input, &output, &problems

	err := command.Run()

	if errors.Is(err, exec.ErrNotFound) {
		return nil, usage("Git is required to read the repository.")
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if err != nil {
		detail := first(strings.TrimSpace(problems.String()), err.Error())

		return nil, usage("Git could not read the repository: " + detail)
	}

	return output.Bytes(), nil
}

// readBlobs passes the content of each file. One that is too large to be a pointer is passed as empty.
func readBlobs(ctx context.Context, directory string, items []blob, visit func(name string, content []byte)) error {
	if len(items) == 0 {
		return nil
	}

	var small []blob
	var request strings.Builder

	for _, item := range items {
		request.WriteString(item.object + "\n")
	}

	sizes, err := runGit(ctx, directory, strings.NewReader(request.String()), "cat-file", "--batch-check=%(objectsize)")

	if err != nil {
		return err
	}

	lines := strings.Fields(string(sizes))

	if len(lines) != len(items) {
		return usage("Git could not read every pointer. The repository may be incomplete.")
	}

	request.Reset()

	for index, item := range items {
		size, err := strconv.ParseInt(lines[index], 10, 64)

		if err != nil || size > pointerLimit {
			visit(item.path, nil)

			continue
		}

		small = append(small, item)

		request.WriteString(item.object + "\n")
	}

	content, err := runGit(ctx, directory, strings.NewReader(request.String()), "cat-file", "--batch")

	if err != nil {
		return err
	}

	reader := bufio.NewReader(bytes.NewReader(content))

	for _, item := range small {
		header, err := reader.ReadString('\n')
		fields := strings.Fields(header)

		if err != nil || len(fields) != 3 {
			return fmt.Errorf("read %s from Git: unexpected answer", item.path)
		}

		size, err := strconv.Atoi(fields[2])

		if err != nil || size < 0 || size > pointerLimit {
			return fmt.Errorf("read %s from Git: unexpected size", item.path)
		}

		body := make([]byte, size+1)

		if _, err := io.ReadFull(reader, body); err != nil {
			return fmt.Errorf("read %s from Git: %w", item.path, err)
		}

		visit(item.path, body[:size])
	}

	return nil
}

// parseConfig reads the few settings that matter from the format of DVC, which is that of INI files.
func parseConfig(content []byte) remotes {
	found := remotes{versioned: map[string]bool{}}
	section, name := "", ""

	for line := range strings.Lines(string(content)) {
		line = strings.TrimSpace(line)

		if strings.HasPrefix(line, "[") {
			section, name = strings.Trim(line, "[]"), ""

			if match := remoteSection.FindStringSubmatch(line); match != nil {
				name = match[1]
			}

			continue
		}

		key, setting, _ := strings.Cut(line, "=")
		key, setting = strings.TrimSpace(key), strings.Trim(strings.TrimSpace(setting), `"'`)

		if section == "core" && key == "remote" {
			found.standard = setting
		}

		if name != "" && (key == "version_aware" || key == "worktree") && strings.EqualFold(setting, "true") {
			found.versioned[name] = true
		}
	}

	return found
}

// nearest returns the configuration of the innermost DVC project that contains a file.
func nearest(settings map[string]remotes, name string) remotes {
	for directory := path.Dir(name); ; directory = path.Dir(directory) {
		if found, exists := settings[directory]; exists || directory == "." {
			return found
		}
	}
}

// parsePointer returns the outputs of a .dvc file. Whatever cannot be imported keeps its place with the reason.
func parsePointer(name string, content []byte, config remotes, remote string) []tracked {
	var file pointerFile

	if err := yaml.Unmarshal(content, &file); err != nil || len(file.Outputs) == 0 {
		return []tracked{{path: name, problem: client.PointerInvalid}}
	}

	outputs := make([]tracked, 0, len(file.Outputs))
	wanted := first(remote, config.standard)

	for _, output := range file.Outputs {
		location := path.Join(path.Dir(name), file.Directory, output.Path)
		used := first(output.Remote, config.standard)
		found := tracked{path: location, digest: output.Digest, legacy: output.Hash == "", size: output.Size}

		if output.Path == "" || !relative(output.Path) || !relative(file.Directory) || !relative(location) ||
			location == "." || location == ".." || strings.HasPrefix(location, "../") {
			outputs = append(outputs, tracked{path: name, problem: client.PointerInvalid})

			continue
		}

		if !pointerDigest.MatchString(found.digest) {
			found.digest = ""
		}

		switch {
		case output.Cache != nil && !*output.Cache:
			found.problem = client.OutputUncached
		case config.versioned[used] || output.Version != "" || len(output.Files) > 0 || !output.Cloud.IsZero():
			found.problem = client.CloudVersioned
		case used != wanted:
			found.problem = client.RemoteOther
		case found.digest == "" || (output.Hash != "" && output.Hash != "md5") ||
			(found.size != nil && *found.size < 0):
			found.problem, found.size = client.PointerInvalid, nil
		}

		outputs = append(outputs, found)
	}

	return outputs
}

// relative reports whether a path from a pointer names something below another directory on every system.
func relative(name string) bool {
	return !strings.HasPrefix(name, "/") && !strings.ContainsRune(name, '\\') && !externalPath.MatchString(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}
