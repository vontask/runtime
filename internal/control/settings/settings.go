// Package settings reads the server's configuration from environment variables.
package settings

import (
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/control/sftp"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
)

const masterLength = 32

// Settings holds validated configuration. Never log it.
type Settings struct {
	// Database is a PostgreSQL connection URL.
	Database string

	// Listen is the TCP address to serve on.
	Listen string

	// Origin is the public URL's scheme and host. Browser requests must come from it.
	Origin *url.URL

	// Agents is the address that agents use where it differs from Origin, and otherwise nil.
	Agents *url.URL

	// Masters returns the master keys, which encrypt stored secrets and sign the audit log. It reads the file again on
	// every call, so a key can be added while the server runs.
	Masters func() ([][]byte, error)

	// Networks lists private networks that audit records may be delivered to.
	Networks []netip.Prefix

	// Proxies lists the networks of reverse proxies whose X-Forwarded-For header is believed.
	Proxies []netip.Prefix

	// Roots verifies identity providers and the receivers of audit records instead of the system's certificates when it is set.
	Roots *x509.CertPool

	// Stream is where the operator wants a copy of every sealed audit record: a file path, "stdout", or nothing.
	Stream string

	// Setup authorises creation of the first administrator. The server generates one when it is empty.
	Setup string

	// Dashboard is a directory of built dashboard files, or empty to serve only the API.
	Dashboard string

	// ExtensionsDisabled makes this server process behave as though extensions are switched off without changing the
	// database. RUNTIME_EXTENSIONS=off sets it.
	ExtensionsDisabled bool

	Assets Assets

	Storage Storage

	// Recovery is where backups of the control plane go and who can read them.
	Recovery Recovery

	// Drivers configures optional external HTTP datastore driver services by name. Empty leaves only the built-in
	// deterministic fake driver and the by-hand external mode.
	Drivers map[string]Driver
	// Transfers bounds what passes through each server and what a workspace can have on its way.
	Transfers transfers.Limits

	// Archives limits what agents pack and unpack.
	Archives sessions.Archives

	// Searches holds the default and the maximum of each limit of a file search.
	Searches sessions.Searches

	// Settling bounds the incremental final pass of a relocation, 30 minutes by default.
	Settling time.Duration

	// PollInterval fields override how often background workers look for work. Zero keeps each worker's default.
	LoopPollInterval time.Duration

	BackupsPollInterval time.Duration

	DeliveryPollInterval time.Duration

	WebhooksPollInterval time.Duration

	MirrorsPollInterval time.Duration

	RecoveriesPollInterval time.Duration

	// UndoWindow is how long the data that a restore replaced stays on the machine after acceptance, 7 days by default.
	UndoWindow time.Duration

	// SFTP configures the optional SFTP listener. An empty Listen disables it.
	SFTP sftp.Config

	// Replica is the address at which other servers of this installation reach this one, or empty when it is the only one.
	Replica string

	// Metrics is the TCP address that serves Prometheus metrics to anybody who can reach it, or empty to serve none.
	Metrics string

	// Mailbox is shared with the updater, or nil when there is none.
	Mailbox *update.Mailbox

	// Updates is where releases are looked for and how they are verified. Load sets the official repository.
	Updates Updates

	Level slog.Level
}

// Updates is how the control plane learns about releases.
type Updates struct {
	Source update.Source

	Verifier *trust.Verifier

	// Version takes the place of the version of this build in tests.
	Version string

	// Interval is the time between two looks at the state of a run. Zero keeps the default.
	Interval time.Duration
}

// Load reads variables through lookup, normally os.Getenv, and reports every problem at once.
func Load(lookup func(string) string) (Settings, error) {
	settings := Settings{
		Database:  lookup("RUNTIME_DATABASE_URL"),
		Listen:    lookup("RUNTIME_LISTEN"),
		Setup:     lookup("RUNTIME_SETUP_TOKEN"),
		Dashboard: lookup("RUNTIME_DASHBOARD_DIR"),
		Stream:    lookup("RUNTIME_AUDIT_STREAM"),
		Metrics:   lookup("RUNTIME_METRICS_LISTEN"),
	}

	var problems []error

	if settings.Database == "" {
		problems = append(problems, errors.New("RUNTIME_DATABASE_URL is required"))
	}

	if settings.Listen == "" {
		settings.Listen = "127.0.0.1:8080"
	}

	origin, err := locate(lookup("RUNTIME_PUBLIC_URL"))

	if err != nil {
		problems = append(problems, err)
	}

	path := lookup("RUNTIME_MASTER_KEY_FILE")

	settings.Masters = func() ([][]byte, error) {
		return unlock(path)
	}

	if _, err := settings.Masters(); err != nil {
		problems = append(problems, err)
	}

	if settings.Networks, err = allow("RUNTIME_DELIVERY_NETWORKS", lookup("RUNTIME_DELIVERY_NETWORKS")); err != nil {
		problems = append(problems, err)
	}

	if settings.Proxies, err = readRoots(lookup("RUNTIME_TRUSTED_PROXIES")); err != nil {
		problems = append(problems, err)
	}

	switch strings.ToLower(strings.TrimSpace(lookup("RUNTIME_EXTENSIONS"))) {
	case "", "on":
	case "off":
		settings.ExtensionsDisabled = true
	default:
		problems = append(problems, errors.New("RUNTIME_EXTENSIONS must be on or off"))
	}

	if level := lookup("RUNTIME_LOG_LEVEL"); level != "" {
		if err := settings.Level.UnmarshalText([]byte(level)); err != nil {
			problems = append(problems, errors.New("RUNTIME_LOG_LEVEL must be debug, info, warn, or error"))
		}
	}

	if value := strings.TrimSuffix(lookup("RUNTIME_REPLICA_URL"), "/"); value != "" {
		if !isAddress(value) {
			problems = append(problems, errors.New("RUNTIME_REPLICA_URL must be an http or https address"))
		}

		settings.Replica = value
	}

	assets, failures := loadAssets(lookup)

	problems = append(problems, failures...)

	storage, failures := loadStorage(lookup("RUNTIME_STORAGE_FILE"), assets)

	problems = append(problems, failures...)

	settings.Transfers, settings.Archives, failures = loadTransfers(lookup)

	problems = append(problems, failures...)

	settings.Searches, failures = loadSearches(lookup)

	problems = append(problems, failures...)

	settings.Drivers, failures = loadDrivers(lookup)

	problems = append(problems, failures...)

	settings.Settling = 30 * time.Minute

	if text := lookup("RUNTIME_SETTLE_TIMEOUT"); text != "" {
		settling, err := time.ParseDuration(text)

		if err != nil || settling <= 0 || settling > 24*time.Hour {
			problems = append(problems, errors.New("RUNTIME_SETTLE_TIMEOUT must be a positive time up to 24h, such as 30m"))
		}

		settings.Settling = settling
	}

	settings.UndoWindow = 7 * 24 * time.Hour

	if text := lookup("RUNTIME_RESTORE_RETENTION"); text != "" {
		window, err := time.ParseDuration(text)

		if err != nil || window < time.Hour || window > 365*24*time.Hour {
			problems = append(problems, errors.New("RUNTIME_RESTORE_RETENTION must be a time from 1h to 8760h, such as 168h"))
		}

		settings.UndoWindow = window
	}

	settings.SFTP = sftp.Config{
		Listen:      strings.TrimSpace(lookup("RUNTIME_SFTP_LISTEN")),
		HostKeyFile: strings.TrimSpace(lookup("RUNTIME_SFTP_HOST_KEY_FILE")),
	}

	if settings.SFTP.Enabled() {
		if err := sftp.ValidateConfig(settings.SFTP); err != nil {
			problems = append(problems, fmt.Errorf("RUNTIME_SFTP_LISTEN/RUNTIME_SFTP_HOST_KEY_FILE: %w", err))
		}
	}

	settings.Mailbox = update.NewMailbox(lookup(update.DirectoryVariable))
	settings.Updates.Source = update.NewRemote()

	// Renewals of the root of trust stay in memory, because the server owns no directory for them.
	settings.Updates.Verifier, err = trust.NewVerifier("")

	if err != nil {
		problems = append(problems, err)
	}

	settings.Recovery, failures = LoadRecovery(lookup)

	problems = append(problems, failures...)
	problems = append(problems, settings.Recovery.overlap(assets, storage, path)...)

	settings.Assets = assets
	settings.Storage = storage
	settings.Origin = origin

	if address := lookup("RUNTIME_AGENT_URL"); address != "" {
		agents, err := locate(address)

		if err != nil {
			problems = append(problems, errors.New("RUNTIME_AGENT_URL must be an http or https address without a path"))
		}

		settings.Agents = agents
	}

	return settings, errors.Join(problems...)
}

func locate(address string) (*url.URL, error) {
	if address == "" {
		address = "http://localhost:8080"
	}

	origin, err := url.Parse(strings.TrimSuffix(address, "/"))

	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Host == "" || origin.Path != "" {
		return nil, errors.New("RUNTIME_PUBLIC_URL must be an http or https address without a path")
	}

	return origin, nil
}

// readRoots refuses a network that contains every address, because then any caller could choose the address they appear to
// have.
func readRoots(list string) ([]netip.Prefix, error) {
	networks, err := allow("RUNTIME_TRUSTED_PROXIES", list)

	for _, network := range networks {
		if network.Bits() == 0 {
			return nil, errors.New("RUNTIME_TRUSTED_PROXIES must not trust every address")
		}
	}

	return networks, err
}

func allow(name string, list string) ([]netip.Prefix, error) {
	var networks []netip.Prefix

	for _, text := range strings.Split(list, ",") {
		if strings.TrimSpace(text) == "" {
			continue
		}

		network, err := netip.ParsePrefix(strings.TrimSpace(text))

		if err != nil {
			return nil, errors.New(name + " must list networks such as 10.0.0.0/8, separated by commas")
		}

		networks = append(networks, network.Masked())
	}

	return networks, nil
}

// unlock reads one key from each line that is not empty.
func unlock(path string) ([][]byte, error) {
	if path == "" {
		return nil, errors.New("RUNTIME_MASTER_KEY_FILE is required")
	}

	content, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("read RUNTIME_MASTER_KEY_FILE: %w", err)
	}

	var masters [][]byte

	for _, line := range strings.Fields(string(content)) {
		master, err := base64.StdEncoding.DecodeString(line)

		if err != nil || len(master) != masterLength {
			return nil, fmt.Errorf(
				"each line of RUNTIME_MASTER_KEY_FILE must contain %d bytes encoded as base64", masterLength,
			)
		}

		masters = append(masters, master)
	}

	if len(masters) == 0 {
		return nil, errors.New("RUNTIME_MASTER_KEY_FILE holds no key")
	}

	return masters, nil
}
