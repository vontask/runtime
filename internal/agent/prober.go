package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// loopback is where published ports are probed when the agent runs directly on the engine's machine.
const loopback = "127.0.0.1"

// probing bounds one readiness attempt.
const probing = 2 * time.Second

// prober checks published ports from outside the application. Providers that publish through a container engine share it.
type prober struct {
	engine *client.Client
	http   *http.Client

	// mutex guards address, which stays empty until the first probe finds it.
	mutex   sync.Mutex
	address string
}

// newProber uses address for every probe, or finds the right one when it is empty.
func newProber(engine *client.Client, address string) *prober {
	refuse := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	transport := &http.Transport{DisableKeepAlives: true}

	return &prober{
		engine:  engine,
		http:    &http.Client{Transport: transport, CheckRedirect: refuse, Timeout: probing},
		address: address,
	}
}

// check makes one attempt at the workload's readiness check. A host replaces the usual address for ports that are
// published on only one of the machine's addresses.
func (prober *prober) check(ctx context.Context, workload release.Workload, observed Observation, host string) error {
	if !observed.running() {
		return errors.New("the container is not running")
	}

	readiness := workload.Readiness

	if readiness.Kind == "" || readiness.Kind == "running" {
		return nil
	}

	address, err := prober.reach(ctx, readiness.Port, observed, host)

	if err != nil {
		return err
	}

	if readiness.Kind == "http" {
		return prober.request(ctx, "http://"+address+"/"+strings.TrimPrefix(readiness.Path, "/"))
	}

	return probeSocket(ctx, address)
}

// reach returns the address and number of a published port. The host means the same as for check. A port with an address
// of its own answers nowhere else.
func (prober *prober) reach(ctx context.Context, name string, observed Observation, host string) (string, error) {
	index := slices.IndexFunc(observed.Ports, func(port release.Port) bool { return port.Name == name })

	if index < 0 || observed.Ports[index].Host == 0 {
		return "", fmt.Errorf("port %s is not published yet", name)
	}

	host = cmp.Or(host, observed.Ports[index].Address)

	if host == "" {
		var err error

		if host, err = prober.locate(ctx); err != nil {
			return "", err
		}
	}

	return net.JoinHostPort(host, strconv.Itoa(observed.Ports[index].Host)), nil
}

func (prober *prober) locate(ctx context.Context) (string, error) {
	prober.mutex.Lock()

	defer prober.mutex.Unlock()

	if prober.address != "" {
		return prober.address, nil
	}

	address, err := findMachine(ctx, prober.engine)

	if err != nil {
		return "", fmt.Errorf("find the address of published ports: %w", err)
	}

	prober.address = address

	return address, nil
}

func (prober *prober) request(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)

	if err != nil {
		return err
	}

	response, err := prober.http.Do(request)

	if err != nil {
		return err
	}

	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 400 {
		return fmt.Errorf("the readiness check returned status %d", response.StatusCode)
	}

	return nil
}

// findMachine returns the address where this process reaches ports published by the engine. Inside a container the
// loopback address belongs to the container itself, and the gateway of its network is the machine.
func findMachine(ctx context.Context, engine *client.Client) (string, error) {
	daemon, err := url.Parse(engine.DaemonHost())

	if err == nil && slices.Contains([]string{"tcp", "http", "https"}, daemon.Scheme) {
		if name := daemon.Hostname(); name != "" && name != "localhost" && !net.ParseIP(name).IsLoopback() {
			return name, nil
		}
	}

	if !isContained() {
		return loopback, nil
	}

	// The engine names a container's host after the container unless somebody chose another name.
	name, err := os.Hostname()

	if err != nil {
		return "", err
	}

	result, err := engine.ContainerInspect(ctx, name, client.ContainerInspectOptions{})

	if errdefs.IsNotFound(err) {
		return "", errors.New("the agent's own container was not found, so set the address to probe")
	}

	if err != nil {
		return "", err
	}

	if result.Container.HostConfig != nil && result.Container.HostConfig.NetworkMode.IsHost() {
		return loopback, nil
	}

	if settings := result.Container.NetworkSettings; settings != nil {
		for _, attached := range settings.Networks {
			if attached != nil && attached.Gateway.IsValid() {
				return attached.Gateway.String(), nil
			}
		}
	}

	return "", errors.New("the agent's own container has no gateway, so set the address to probe")
}

// isContained looks for the files that Docker and Podman put into every container.
func isContained() bool {
	return slices.ContainsFunc([]string{"/.dockerenv", "/run/.containerenv"}, func(path string) bool {
		_, err := os.Stat(path)

		return err == nil
	})
}

// probeSocket waits briefly after connecting. Docker's own proxy accepts connections before the application listens and
// then closes them, so an accepted connection alone proves nothing.
func probeSocket(ctx context.Context, address string) error {
	dialer := net.Dialer{Timeout: probing}
	connection, err := dialer.DialContext(ctx, "tcp", address)

	if err != nil {
		return err
	}

	defer connection.Close()

	if err := connection.SetReadDeadline(time.Now().Add(probing / 4)); err != nil {
		return err
	}

	_, err = connection.Read(make([]byte, 1))

	if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		return nil
	}

	if errors.Is(err, io.EOF) {
		return errors.New("the connection was closed before the application answered")
	}

	return err
}

func checkReadiness(workload release.Workload) error {
	readiness := workload.Readiness

	switch readiness.Kind {
	case "", "running":
		return nil
	case release.ReadyConsole:
		_, err := regexp.Compile(readiness.Pattern)

		if err != nil || readiness.Pattern == "" {
			return fmt.Errorf("%w: readiness needs a valid pattern", ErrWorkload)
		}

		return nil
	case "tcp", "http":
		for _, port := range workload.Ports {
			if port.Name == readiness.Port && cmp.Or(port.Protocol, "tcp") == "tcp" {
				return nil
			}
		}

		return fmt.Errorf("%w: readiness names an unknown tcp port %q", ErrWorkload, readiness.Port)
	default:
		return fmt.Errorf("%w: unknown readiness kind %q", ErrWorkload, readiness.Kind)
	}
}

// describeState fills in what a container's state says about its application.
func describeState(observation *Observation, id string, state *container.State) {
	if state == nil {
		return
	}

	if started, err := time.Parse(time.RFC3339Nano, state.StartedAt); err == nil && !started.IsZero() {
		observation.Started = &started
	}

	observation.Process = id + "@" + state.StartedAt

	switch {
	case state.Restarting:
		observation.State = protocol.StateFailed
		observation.Message = fmt.Sprintf("exited with code %d and is restarting", state.ExitCode)
	case state.Dead:
		observation.State = protocol.StateFailed
		observation.Message = "the engine could not remove the container"
	case state.Paused:
		observation.Message = "the container is paused"
	case state.Running:
		observation.State = protocol.StateRunning
	case state.OOMKilled:
		observation.State = protocol.StateFailed
		observation.Message = "the container ran out of memory"
	case state.ExitCode == killed:
		observation.Message = "the container was killed, possibly for using too much memory"
	case state.ExitCode != 0:
		observation.Message = fmt.Sprintf("exited with code %d", state.ExitCode)
	}
}
