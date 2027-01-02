package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Driver is the installation configuration of one external HTTP datastore driver service. It never holds a
// credential in a field that is logged or serialised; Secret is read from SecretFile at load time.
type Driver struct {
	Name string

	Endpoint string

	// Secret signs every request with HMAC-SHA256. Never log it.
	Secret []byte

	// File is where Secret was read from.
	File string

	Timeout time.Duration

	Attempts int

	AllowHTTP bool

	Networks []netip.Prefix
}

const (
	defaultDriverTimeout = 15 * time.Second

	defaultDriverAttempts = 3
)

type driversFile struct {
	Drivers map[string]driverFile `yaml:"drivers"`
}

type driverFile struct {
	Endpoint   string   `yaml:"endpoint"`
	SecretFile string   `yaml:"secret_file"`
	Timeout    string   `yaml:"timeout"`
	Attempts   int      `yaml:"attempts"`
	AllowHTTP  bool     `yaml:"allow_http"`
	Networks   []string `yaml:"networks"`
}

var driverNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// loadDrivers reads the file that RUNTIME_DRIVERS_FILE names. The file holds one YAML document keyed by driver name.
func loadDrivers(lookup func(string) string) (map[string]Driver, []error) {
	path := lookup("RUNTIME_DRIVERS_FILE")

	if path == "" {
		return map[string]Driver{}, nil
	}

	content, err := os.ReadFile(path)

	var failure *fs.PathError

	if errors.As(err, &failure) {
		return map[string]Driver{}, []error{fmt.Errorf("RUNTIME_DRIVERS_FILE cannot be read: %w", failure.Err)}
	}

	if err != nil {
		return map[string]Driver{}, []error{errors.New("RUNTIME_DRIVERS_FILE cannot be read")}
	}

	var file driversFile

	decoder := yaml.NewDecoder(bytes.NewReader(content))

	decoder.KnownFields(true)

	if err := decoder.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return map[string]Driver{}, []error{describeDriversYAML(err)}
	}

	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return map[string]Driver{}, []error{errors.New("RUNTIME_DRIVERS_FILE must hold a single YAML document")}
	}

	return convertDrivers(file)
}

func describeDriversYAML(err error) error {
	text := err.Error()

	if field := fieldPattern.FindString(text); field != "" {
		return errors.New("RUNTIME_DRIVERS_FILE is not valid: " + field)
	}

	if line := linePattern.FindString(text); line != "" {
		return errors.New("RUNTIME_DRIVERS_FILE is not valid at " + line)
	}

	return errors.New("RUNTIME_DRIVERS_FILE is not valid YAML")
}

func convertDrivers(file driversFile) (map[string]Driver, []error) {
	drivers := map[string]Driver{}
	var problems []error

	for _, name := range slices.Sorted(maps.Keys(file.Drivers)) {
		if !driverNamePattern.MatchString(name) {
			problems = append(problems, fmt.Errorf(
				"driver %q: the name must consist of lowercase letters, digits, and hyphens", name,
			))

			continue
		}

		if name == "external" || name == "fake" {
			problems = append(problems, fmt.Errorf("driver %q: the name is reserved", name))

			continue
		}

		configured, failures := convertDriver(name, file.Drivers[name])

		for _, failure := range failures {
			problems = append(problems, fmt.Errorf("driver %s: %w", name, failure))
		}

		drivers[name] = configured
	}

	return drivers, problems
}

func convertDriver(name string, file driverFile) (Driver, []error) {
	var problems []error

	configured := Driver{Name: name, Endpoint: strings.TrimRight(file.Endpoint, "/"), Timeout: defaultDriverTimeout,
		Attempts: defaultDriverAttempts, AllowHTTP: file.AllowHTTP, File: file.SecretFile}

	if !validDriverEndpoint(configured.Endpoint, file.AllowHTTP) {
		problems = append(problems, errors.New("endpoint must be an https address without a user, query, or fragment"))
	}

	if file.SecretFile == "" {
		problems = append(problems, errors.New("secret_file is required"))
	} else {
		content, err := os.ReadFile(file.SecretFile)

		var failure *fs.PathError

		if errors.As(err, &failure) {
			problems = append(problems, fmt.Errorf("secret_file cannot be read: %w", failure.Err))
		} else if err != nil {
			problems = append(problems, errors.New("secret_file cannot be read"))
		} else if secret := strings.TrimSpace(string(content)); secret == "" {
			problems = append(problems, errors.New("secret_file is empty"))
		} else if len(secret) < 16 {
			problems = append(problems, errors.New("secret_file must contain at least 16 bytes"))
		} else {
			configured.Secret = []byte(secret)
		}
	}

	if file.Timeout != "" {
		timeout, err := time.ParseDuration(file.Timeout)

		if err != nil || timeout < 100*time.Millisecond || timeout > 2*time.Minute {
			problems = append(problems, errors.New("timeout must be a duration from 100ms to 2m"))
		} else {
			configured.Timeout = timeout
		}
	}

	if file.Attempts != 0 && (file.Attempts < 1 || file.Attempts > 5) {
		problems = append(problems, errors.New("attempts must be from 1 to 5"))
	} else if file.Attempts > 0 {
		configured.Attempts = file.Attempts
	}

	for _, text := range file.Networks {
		network, err := netip.ParsePrefix(strings.TrimSpace(text))

		if err != nil {
			problems = append(problems, fmt.Errorf("networks must list prefixes such as 10.0.0.0/8, not %q", text))

			continue
		}

		configured.Networks = append(configured.Networks, network.Masked())
	}

	return configured, problems
}

func validDriverEndpoint(endpoint string, allowHTTP bool) bool {
	parsed, err := url.Parse(endpoint)

	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery ||
		parsed.Fragment != "" || parsed.Opaque != "" || (parsed.Path != "" && parsed.Path != "/") {
		return false
	}

	if parsed.Scheme == "https" {
		return true
	}

	return allowHTTP && parsed.Scheme == "http"
}
