package resolve

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/vontask/runtime/internal/release"
)

const (
	// maxNesting exceeds the depth of any valid workload and bounds the work of merging one.
	maxNesting = 16

	// maxSeconds keeps durations inside the range that every provider accepts.
	maxSeconds = 86_400
)

var errWorkload = errors.New("the workload is not a JSON object with unique names and limited nesting")

// mergeWorkloadLayer applies a JSON Merge Patch.
func mergeWorkloadLayer(target jsontext.Value, patch jsontext.Value, depth int) (jsontext.Value, error) {
	if depth > 0 && patch.Kind() != '{' {
		return patch, nil
	}

	if depth > maxNesting {
		return nil, errWorkload
	}

	var changes map[string]jsontext.Value

	if json.Unmarshal(patch, &changes) != nil || changes == nil {
		return nil, errWorkload
	}

	merged := map[string]jsontext.Value{}

	if target.Kind() == '{' && json.Unmarshal(target, &merged) != nil {
		return nil, errWorkload
	}

	for name, change := range changes {
		if change.Kind() == 'n' {
			delete(merged, name)

			continue
		}

		value, err := mergeWorkloadLayer(merged[name], change, depth+1)

		if err != nil {
			return nil, err
		}

		merged[name] = value
	}

	return json.Marshal(merged, json.Deterministic(true))
}

// decodeWorkloadStrictly returns every unknown or mistyped field, by removing each one and decoding again.
func decodeWorkloadStrictly(content jsontext.Value) (release.Workload, []string) {
	var problems []string

	for {
		var workload release.Workload

		err := json.Unmarshal(content, &workload, json.RejectUnknownMembers(true))

		if err == nil {
			return workload, problems
		}

		var failure *json.SemanticError

		if !errors.As(err, &failure) {
			return release.Workload{}, append(problems, "the document cannot be decoded")
		}

		location := slices.Collect(failure.JSONPointer.Tokens())
		field := strings.Join(location, ".")

		if errors.Is(err, json.ErrUnknownName) {
			problems = append(problems, field+" is not a workload field")
		} else {
			problems = append(problems, field+" has the wrong type")
		}

		reduced, ok := removeWorkloadField(content, location)

		if !ok {
			return release.Workload{}, problems
		}

		content = reduced
	}
}

// removeWorkloadField replaces an array item with null instead of removing it, so that later locations stay correct.
func removeWorkloadField(content jsontext.Value, location []string) (jsontext.Value, bool) {
	if len(location) == 0 {
		return nil, false
	}

	name := location[0]

	if content.Kind() == '{' {
		var fields map[string]jsontext.Value

		if json.Unmarshal(content, &fields) != nil || fields[name] == nil {
			return nil, false
		}

		if len(location) == 1 {
			delete(fields, name)
		} else {
			reduced, ok := removeWorkloadField(fields[name], location[1:])

			if !ok {
				return nil, false
			}

			fields[name] = reduced
		}

		encoded, err := json.Marshal(fields, json.Deterministic(true))

		return encoded, err == nil
	}

	var items []jsontext.Value

	index, err := strconv.Atoi(name)

	if err != nil || json.Unmarshal(content, &items) != nil || index < 0 || index >= len(items) {
		return nil, false
	}

	if len(location) == 1 {
		items[index] = jsontext.Value("null")
	} else {
		reduced, ok := removeWorkloadField(items[index], location[1:])

		if !ok {
			return nil, false
		}

		items[index] = reduced
	}

	encoded, err := json.Marshal(items)

	return encoded, err == nil
}

// containsNullItem finds a null inside an array, which JSON Merge Patch keeps.
func containsNullItem(content jsontext.Value) bool {
	decoder := jsontext.NewDecoder(bytes.NewReader(content))

	for {
		token, err := decoder.ReadToken()

		if err != nil {
			return false
		}

		if token.Kind() == 'n' {
			return true
		}
	}
}

// checkWorkloadRules returns every rule that a decoded workload breaks, in a stable order.
func checkWorkloadRules(workload release.Workload) []string {
	problems := checkProcessRules(workload)

	if mount := workload.Mount; mount != "" && !validMountPath(mount) {
		problems = append(problems, "mount must be an absolute, normalised path below the root")
	}

	if workload.Resources.MemoryBytes < 0 || workload.Resources.CPUMillis < 0 {
		problems = append(problems, "resources must not be negative")
	}

	if !withinTimeRange(workload.StopSeconds) {
		problems = append(problems, fmt.Sprintf("stopSeconds must be between 0 and %d", maxSeconds))
	}

	problems = append(problems, checkPortRules(workload.Ports)...)

	problems = append(problems, checkReadinessRules(workload)...)
	problems = append(problems, checkHookRules(workload.Hooks)...)
	problems = append(problems, checkLimitRules(workload)...)
	problems = append(problems, checkVolumeRules(workload)...)
	problems = append(problems, checkCrashRules(workload.Crash)...)
	problems = append(problems, checkProcedureRules(workload)...)
	problems = append(problems, checkStopRules(workload.Stop)...)
	problems = append(problems, checkSettingRules(workload.Settings)...)
	problems = append(problems, checkMetricRules(workload)...)

	if threshold := workload.Rollout.FailureThreshold; threshold < 0 || threshold > maxThreshold {
		problems = append(problems, fmt.Sprintf("rollout.failureThreshold must be between 0 and %d", maxThreshold))
	}

	return problems
}

func checkProcessRules(workload release.Workload) []string {
	var problems []string

	if hasControlCharacter(workload.Image) || strings.ContainsFunc(workload.Image, unicode.IsSpace) {
		problems = append(problems, "image must not contain spaces or control characters")
	}

	if len(workload.Command) > 0 && workload.Command[0] == "" {
		problems = append(problems, "command must begin with a program")
	}

	if !release.ValidUser(workload.User) {
		problems = append(problems, "user must be a number, or two numbers joined by a colon")
	}

	for index, argument := range workload.Command {
		if strings.ContainsRune(argument, 0) {
			problems = append(problems, fmt.Sprintf("command.%d must not contain a null character", index))
		}
	}

	for _, key := range slices.Sorted(maps.Keys(workload.Environment)) {
		if key == "" || strings.Contains(key, "=") || hasControlCharacter(key) {
			problems = append(problems, fmt.Sprintf("environment has an invalid variable name %q", key))
		} else if strings.ContainsRune(workload.Environment[key], 0) {
			problems = append(problems, fmt.Sprintf("environment.%s must not contain a null character", key))
		}
	}

	return problems
}

func validMountPath(mount string) bool {
	return path.IsAbs(mount) && mount != "/" && path.Clean(mount) == mount && !strings.ContainsAny(mount, `\:`) &&
		!hasControlCharacter(mount)
}

func hasControlCharacter(text string) bool {
	return strings.ContainsFunc(text, unicode.IsControl)
}

func withinTimeRange(seconds int) bool {
	return seconds >= 0 && seconds <= maxSeconds
}

// binding is a port number as one transport protocol uses it.
type binding struct {
	number int

	protocol string
}

func checkPortRules(ports []release.Port) []string {
	var problems []string

	names := map[string]bool{}
	containers := map[binding]bool{}
	hosts := map[binding]bool{}

	for index, port := range ports {
		report := func(reason string) {
			problems = append(problems, fmt.Sprintf("ports.%d %s", index, reason))
		}

		protocol := port.Protocol

		if protocol == "" {
			protocol = "tcp"
		}

		container := binding{number: port.Container, protocol: protocol}
		host := binding{number: port.Host, protocol: protocol}

		if !ValidVariableName(port.Name) || strings.Contains(port.Name, ".") {
			report("needs a name of lowercase letters, digits, and hyphens")
		} else if names[port.Name] {
			report("repeats the name of another port")
		}

		if protocol != "tcp" && protocol != "udp" {
			report("must use the protocol tcp or udp")
		}

		if port.Container < 1 || port.Container > 65535 {
			report("needs a container port between 1 and 65535")
		} else if containers[container] {
			report("repeats the container port of another port")
		}

		if port.Host < 0 || port.Host > 65535 {
			report("needs a host port between 0 and 65535")
		} else if port.Host != 0 && hosts[host] {
			report("repeats the host port of another port")
		}

		if port.Address != "" && !validPortAddress(port.Address) {
			report("needs an IPv4 address of the machine, or none to use every address")
		}

		names[port.Name] = true
		containers[container] = true
		hosts[host] = true
	}

	return problems
}

// validPortAddress accepts only the usual spelling of an address, so that two ports with the same one compare as equal.
func validPortAddress(text string) bool {
	address, err := netip.ParseAddr(text)

	return err == nil && address.Is4() && !address.IsUnspecified() && !address.IsMulticast()
}

func checkReadinessRules(workload release.Workload) []string {
	var problems []string

	readiness := workload.Readiness

	problems = append(problems, checkPatternRules(readiness)...)

	switch readiness.Kind {
	case "", "running", release.ReadyConsole:
		if readiness.Port != "" || readiness.Path != "" {
			problems = append(problems, "readiness.port and readiness.path need the kind tcp or http")
		}
	case "tcp", "http":
		position := slices.IndexFunc(workload.Ports, func(port release.Port) bool {
			return port.Name == readiness.Port
		})

		if readiness.Port == "" || position < 0 {
			problems = append(problems, "readiness.port must name one of the workload's ports")
		} else if workload.Ports[position].Protocol == "udp" {
			problems = append(problems, "readiness.port must name a tcp port")
		}

		if readiness.Path != "" && !validReadinessPath(readiness) {
			problems = append(problems, "readiness.path needs the kind http and a valid path that begins with a slash")
		}
	default:
		problems = append(problems, "readiness.kind must be running, tcp, http, or console")
	}

	if !withinTimeRange(readiness.TimeoutSeconds) {
		problems = append(problems, fmt.Sprintf("readiness.timeoutSeconds must be between 0 and %d", maxSeconds))
	}

	return problems
}

func validReadinessPath(readiness release.Readiness) bool {
	_, err := url.ParseRequestURI(readiness.Path)

	return err == nil && readiness.Kind == "http" && strings.HasPrefix(readiness.Path, "/")
}
