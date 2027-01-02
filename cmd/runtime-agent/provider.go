package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/vontask/runtime/internal/agent"
)

const (
	networkRanges = "10.213.0.0/16,172.30.0.0/16"
	probeUsage    = "Address of published ports for readiness probes, or empty to detect"
)

// maximumKey is far above the length of any panel's key.
const maximumKey = 4096

// resolversVariable names the DNS servers of new containers.
const resolversVariable = "RUNTIME_DNS_SERVERS"

type closer interface {
	agent.Provider

	Close() error
}

// connect builds one provider. The caller must run the returned function, even though most providers hold nothing.
func connect(name, directory, probe string, networks []netip.Prefix, lookup func(string) string) (
	agent.Provider, func() error, error,
) {
	var provider closer
	var err error

	switch name {
	case "docker":
		provider, err = connectDocker(networks, probe, lookup(resolversVariable))
	case "files":
		return agent.Files{}, func() error { return nil }, nil
	case "pterodactyl", "pelican":
		var settings agent.PanelSettings

		settings, err = parsePanel(name, lookup)

		if err != nil {
			return nil, nil, err
		}

		settings.Records = filepath.Join(directory, "providers", name)
		settings.Probe = probe

		if name == "pelican" {
			provider, err = agent.NewPelican(settings)
		} else {
			provider, err = agent.NewPterodactyl(settings)
		}
	default:
		return nil, nil, fmt.Errorf("unknown option %q for what instances run with", name)
	}

	if err != nil {
		return nil, nil, err
	}

	return provider, provider.Close, nil
}

func connectDocker(networks []netip.Prefix, probe, servers string) (closer, error) {
	resolvers, err := splitResolvers(servers)

	if err != nil {
		return nil, err
	}

	docker, err := agent.NewDocker(networks, probe)

	if err != nil {
		return nil, err
	}

	docker.Consult(resolvers)

	return docker, nil
}

// splitResolvers returns nothing for an empty text, which leaves the choice to the engine.
func splitResolvers(text string) ([]netip.Addr, error) {
	var resolvers []netip.Addr

	for part := range strings.SplitSeq(text, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}

		resolver, err := netip.ParseAddr(part)

		if err != nil || resolver.IsUnspecified() {
			return nil, fmt.Errorf("%s must list IP addresses such as 10.0.0.53, not %q", resolversVariable, part)
		}

		resolvers = append(resolvers, resolver)
	}

	return resolvers, nil
}

// parsePanel reads a panel's settings from environment variables only, because its keys must not become arguments.
func parsePanel(name string, lookup func(string) string) (agent.PanelSettings, error) {
	prefix := "RUNTIME_" + strings.ToUpper(name) + "_"

	settings := agent.PanelSettings{
		Address: lookup(prefix + "URL"),
		Volumes: lookup(prefix + "VOLUMES"),
	}

	if settings.Volumes == "" {
		settings.Volumes = "/var/lib/" + name + "/volumes"
	}

	var failures []error

	for variable, target := range map[string]*string{
		"APPLICATION_KEY": &settings.ApplicationKey,
		"CLIENT_KEY":      &settings.ClientKey,
	} {
		key, err := readKey(prefix+variable, lookup)

		if err != nil {
			failures = append(failures, err)
		}

		*target = key
	}

	for variable, target := range map[string]*int{
		"NODE": &settings.Node, "USER": &settings.User, "EGG": &settings.Egg,
	} {
		number, err := strconv.Atoi(lookup(prefix + variable))

		if err != nil || number < 1 {
			failures = append(failures, fmt.Errorf("%s must be the ID that the panel shows", prefix+variable))
		}

		*target = number
	}

	var err error

	if value := lookup(prefix + "CREATE"); value == "" {
		settings.Create = true
	} else if settings.Create, err = strconv.ParseBool(value); err != nil {
		failures = append(failures, fmt.Errorf("%s must be true or false", prefix+"CREATE"))
	}

	if value := lookup(prefix + "INSTALL_LIMIT"); value != "" {
		settings.Install, err = time.ParseDuration(value)

		if err != nil || settings.Install <= 0 {
			failures = append(failures, fmt.Errorf("%s must be a positive duration such as 5m", prefix+"INSTALL_LIMIT"))
		}
	}

	return settings, errors.Join(failures...)
}

// readKey never puts the key or the file's content in an error.
func readKey(variable string, lookup func(string) string) (string, error) {
	key, path := lookup(variable), lookup(variable+"_FILE")

	if (key == "") == (path == "") {
		return "", fmt.Errorf("set either %s or %s_FILE", variable, variable)
	}

	if path != "" {
		content, err := os.ReadFile(path)

		if err != nil {
			return "", fmt.Errorf("read %s_FILE: %w", variable, err)
		}

		key = strings.TrimSpace(string(content))
	}

	if key == "" || len(key) > maximumKey || strings.ContainsFunc(key, func(letter rune) bool {
		return letter <= ' ' || letter > '~'
	}) {
		return "", fmt.Errorf("%s is not a valid key", variable)
	}

	return key, nil
}

// adopt lists what other agents left behind, or takes over one object when take is set.
func adopt(arguments []string, take bool) (failure error) {
	var directory, name, probe, networks, instance, object string

	command := "orphans"

	if take {
		command = "adopt"
	}

	fallback := func(variable, value string) string {
		if set := os.Getenv(variable); set != "" {
			return set
		}

		return value
	}

	flags := flag.NewFlagSet("runtime-agent "+command, flag.ContinueOnError)
	directory = fallback("RUNTIME_DATA_DIRECTORY", defaultDirectory())
	networks = fallback("RUNTIME_NETWORK_RANGES", networkRanges)
	probe = os.Getenv("RUNTIME_PROBE_ADDRESS")

	flags.StringVar(&directory, "data", directory, "The agent's data directory ($RUNTIME_DATA_DIRECTORY)")
	flags.StringVar(&name, "provider", "docker", "What instances run with: docker, pterodactyl, or pelican")

	if take {
		flags.StringVar(&instance, "instance", "", "ID of the instance in Runtime")
		flags.StringVar(&object, "object", "", "Container ID or server number, needed when it is not the only match")
	}

	if err := flags.Parse(arguments); err != nil {
		return err
	}

	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	if take && instance == "" {
		return errors.New("name the instance with -instance")
	}

	ranges, err := splitRanges(networks)

	if err != nil {
		return err
	}

	provider, release, err := connect(name, directory, probe, ranges, os.Getenv)

	if err != nil {
		return err
	}

	defer func() { failure = errors.Join(failure, release()) }()

	adoption, err := agent.NewAdoption(directory, provider)

	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	defer stop()

	if take {
		if err := adoption.Take(ctx, instance, object); err != nil {
			return err
		}

		fmt.Println("Adopted. Deploy the instance again to bring it to its release.")

		return nil
	}

	strays, err := adoption.List(ctx)

	if err != nil {
		return err
	}

	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	fmt.Fprintln(table, "INSTANCE\tOBJECT\tNAME\tSTATE\tAGENT")

	for _, stray := range strays {
		fmt.Fprintf(table, "%s\t%s\t%q\t%s\t%s\n", stray.Instance, stray.Object, stray.Name, stray.State, stray.Owner)
	}

	return table.Flush()
}
