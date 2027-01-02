package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/vontask/runtime/internal/client"
)

const (
	kindToken   = "token"
	kindSession = "session"

	defaultProfile = "default"
)

type credential struct {
	Kind  string `json:"kind,omitempty"`
	Value string `json:"value,omitempty"`
}

type profile struct {
	Server    string `json:"server"`
	Workspace string `json:"workspace,omitempty"`
	Insecure  bool   `json:"insecure,omitempty"`

	// Public is the address of the dashboard, if Server is another address of the same installation.
	Public string `json:"publicUrl,omitempty"`

	Credential credential `json:"credential,omitzero"`
}

type registry struct {
	Current  string             `json:"current,omitempty"`
	Profiles map[string]profile `json:"contexts"`

	path string
}

type endpoint struct {
	profile profile
	secret  credential
}

func (cli *console) registry() (*registry, error) {
	path := cli.streams.Environment("RUNTIME_CONFIG")

	if path == "" {
		directory, err := os.UserConfigDir()

		if err != nil {
			return nil, fmt.Errorf("find the configuration directory: %w", err)
		}

		path = filepath.Join(directory, "vontask-runtime", "config.json")
	}

	store := &registry{Profiles: map[string]profile{}, path: path}

	content, err := os.ReadFile(path)

	if errors.Is(err, fs.ErrNotExist) {
		return store, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the configuration: %w", err)
	}

	// The decoder's message can quote the file, which holds credentials.
	if json.Unmarshal(content, store) != nil {
		return nil, fmt.Errorf("the configuration at %s is not valid JSON", path)
	}

	if store.Profiles == nil {
		store.Profiles = map[string]profile{}
	}

	return store, nil
}

func (store *registry) save() error {
	content, err := json.MarshalIndent(store, "", "  ")

	if err != nil {
		return fmt.Errorf("encode the configuration: %w", err)
	}

	directory := filepath.Dir(store.path)

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create the configuration directory: %w", err)
	}

	// CreateTemp opens with mode 0600. Windows relies on the user profile's access control instead.
	file, err := os.CreateTemp(directory, "config-*.tmp")

	if err != nil {
		return fmt.Errorf("write the configuration: %w", err)
	}

	defer os.Remove(file.Name())

	_, err = file.Write(content)

	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write the configuration: %w", err)
	}

	if err := os.Rename(file.Name(), store.path); err != nil {
		return fmt.Errorf("replace the configuration: %w", err)
	}

	return nil
}

func (store *registry) selected(cli *console) (string, profile, error) {
	name := first(cli.flags.profile, cli.streams.Environment("RUNTIME_CONTEXT"))

	explicit := name != ""

	if !explicit {
		name = store.Current
	}

	chosen, found := store.Profiles[name]

	if explicit && !found {
		return name, chosen, usage(fmt.Sprintf("There is no context named %q.", name))
	}

	return name, chosen, nil
}

func normalise(address string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(address))

	// The URL is not echoed because a mistyped one can hold a password.
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", usage("The server must be an http or https URL.")
	}

	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", usage("The server URL must not contain a user, query, or fragment.")
	}

	path := strings.TrimSuffix(strings.TrimRight(parsed.Path, "/"), "/api/v1")

	return parsed.Scheme + "://" + parsed.Host + strings.TrimRight(path, "/"), nil
}

func (cli *console) destination() (endpoint, error) {
	var chosen endpoint

	store, err := cli.registry()

	if err != nil {
		return chosen, err
	}

	_, stored, err := store.selected(cli)

	if err != nil {
		return chosen, err
	}

	address := first(cli.flags.server, cli.streams.Environment("RUNTIME_SERVER"), stored.Server)

	if address == "" {
		return chosen, usage("No server. Set --server or RUNTIME_SERVER, or run runtime context add.")
	}

	server, err := normalise(address)

	if err != nil {
		return chosen, err
	}

	chosen.profile = profile{Server: server, Workspace: stored.Workspace, Insecure: cli.flags.insecure}

	if server == stored.Server {
		chosen.secret = stored.Credential
		chosen.profile.Insecure = chosen.profile.Insecure || stored.Insecure
		chosen.profile.Public = stored.Public
	}

	if cli.flags.public != "" {
		if chosen.profile.Public, err = normalise(cli.flags.public); err != nil {
			return chosen, err
		}
	}

	switch {
	case cli.flags.secrets != "":
		content, err := os.ReadFile(cli.flags.secrets)

		if err != nil {
			return chosen, usage("Could not read the token file: " + err.Error())
		}

		chosen.secret = credential{Kind: kindToken, Value: strings.TrimSpace(string(content))}
	case cli.streams.Environment("RUNTIME_TOKEN") != "":
		chosen.secret = credential{Kind: kindToken, Value: strings.TrimSpace(cli.streams.Environment("RUNTIME_TOKEN"))}
	}

	cli.sensitive = append(cli.sensitive, chosen.secret.Value)

	return chosen, nil
}

// dial builds a client for one server and credential.
func (cli *console) dial(target profile, secret credential) (*client.Client, error) {
	wire := newTransport(secret, target.Insecure, cli.streams.Interval)

	if target.Public != "" {
		address, err := url.Parse(target.Public)

		if err != nil {
			return nil, usage("The public URL is not valid.")
		}

		wire.origin = address.Scheme + "://" + address.Host
	}

	if cli.flags.verbose {
		wire.trace = cli.streams.Errors
	}

	api, err := client.NewClient(target.Server+"/api/v1", client.WithHTTPClient(wire))

	if err != nil {
		return nil, fmt.Errorf("create the client: %w", err)
	}

	return api, nil
}

func (cli *console) connect() (*client.Client, error) {
	if cli.api != nil {
		return cli.api, nil
	}

	chosen, err := cli.destination()

	if err != nil {
		return nil, err
	}

	cli.api, err = cli.dial(chosen.profile, chosen.secret)

	return cli.api, err
}

func first(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}

	return ""
}
