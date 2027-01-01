package updater

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/update"
)

const (
	// LabelUpdater marks the only container that an updater may change. Its value is the name of the updater.
	LabelUpdater = "com.vontask.runtime.updater"

	// labelVersion marks a container that an updater created.
	labelVersion = "com.vontask.runtime.version"

	// previousSuffix is added to the name of a stopped container until the new version is kept.
	previousSuffix = "-previous"
)

// DockerOptions configures a Docker.
type DockerOptions struct {
	Component update.Component

	// Name is the value of LabelUpdater on the container.
	Name string

	// Settings is the file with the variables of the Compose project, or empty when there is none.
	Settings string

	Logger *slog.Logger

	// repository replaces the official one in tests.
	repository string

	trip func(point string) error
}

// Docker replaces the container of a component with one that has the same configuration and a new image.
type Docker struct {
	options DockerOptions
	engine  *client.Client
}

// NewDocker reads the standard Docker environment variables. The caller closes the driver.
func NewDocker(options DockerOptions) (*Docker, error) {
	engine, err := client.New(client.FromEnv)

	if err != nil {
		return nil, fmt.Errorf("configure docker client: %w", err)
	}

	if options.repository == "" {
		options.repository = update.AgentImage

		if options.Component == update.ComponentServer {
			options.repository = update.ServerImage
		}
	}

	if options.Logger == nil {
		options.Logger = slog.New(slog.DiscardHandler)
	}

	return &Docker{options: options, engine: engine}, nil
}

// Close releases connections to the engine.
func (docker *Docker) Close() error {
	return docker.engine.Close()
}

// Kind returns how the component is installed.
func (docker *Docker) Kind() update.Kind {
	return update.KindDocker
}

func (docker *Docker) trip(point string) error {
	if docker.options.trip == nil {
		return nil
	}

	return docker.options.trip(point)
}

// find separates the container of a new version from the previous one. Either can be nil.
func (docker *Docker) find(ctx context.Context, version string) (next, previous *container.InspectResponse, _ error) {
	filters := client.Filters{}.Add("label", LabelUpdater+"="+docker.options.Name)
	listed, err := docker.engine.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})

	if err != nil {
		return nil, nil, fmt.Errorf("list containers: %w", err)
	}

	for _, item := range listed.Items {
		found, err := docker.engine.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{})

		if errdefs.IsNotFound(err) {
			continue
		}

		if err != nil {
			return nil, nil, fmt.Errorf("inspect container: %w", err)
		}

		target := &previous

		if version != "" && found.Container.Config.Labels[labelVersion] == version {
			target = &next
		}

		if *target != nil {
			return nil, nil, fmt.Errorf("more than one container has the label %s=%s", LabelUpdater, docker.options.Name)
		}

		*target = &found.Container
	}

	return next, previous, nil
}

// Installed asks the image, because a tag says nothing about what was built. During an update the container of the
// previous version decides.
func (docker *Docker) Installed(ctx context.Context) (string, error) {
	filters := client.Filters{}.Add("label", LabelUpdater+"="+docker.options.Name)
	listed, err := docker.engine.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})

	if err != nil {
		return "", fmt.Errorf("list containers: %w", err)
	}

	if len(listed.Items) == 0 {
		return "", fmt.Errorf("no container has the label %s=%s", LabelUpdater, docker.options.Name)
	}

	chosen := listed.Items[0]

	for _, item := range listed.Items {
		if slices.ContainsFunc(item.Names, func(name string) bool { return strings.HasSuffix(name, previousSuffix) }) {
			chosen = item
		}
	}

	return docker.introduce(ctx, chosen.ImageID)
}

// introduce runs an image once without a network, mounts, or the configuration of the component.
func (docker *Docker) introduce(ctx context.Context, image string) (string, error) {
	limited, cancel := context.WithTimeout(ctx, 2*introducing)

	defer cancel()

	output, err := docker.once(limited, client.ContainerCreateOptions{
		Config:     &container.Config{Image: image, Cmd: []string{"version"}},
		HostConfig: &container.HostConfig{NetworkMode: "none", ReadonlyRootfs: true},
	})

	return strings.TrimSpace(string(output)), err
}

// once runs a container to its end and removes it.
func (docker *Docker) once(ctx context.Context, options client.ContainerCreateOptions) (_ []byte, failure error) {
	created, err := docker.engine.ContainerCreate(ctx, options)

	if err != nil {
		return nil, fmt.Errorf("create container: %w", err)
	}

	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), introducing)

		defer cancel()

		_, err := docker.engine.ContainerRemove(cleanup, created.ID, client.ContainerRemoveOptions{Force: true})

		if err != nil {
			docker.options.Logger.Warn("A finished container could not be removed.", "error", err)
		}
	}()

	if _, err := docker.engine.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return nil, fmt.Errorf("start container: %w", err)
	}

	waiting := docker.engine.ContainerWait(ctx, created.ID, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})

	var code int64

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-waiting.Error:
		return nil, fmt.Errorf("wait for container: %w", err)
	case result := <-waiting.Result:
		code = result.StatusCode
	}

	logs, err := docker.engine.ContainerLogs(ctx, created.ID, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true,
	})

	if err != nil {
		return nil, fmt.Errorf("read container output: %w", err)
	}

	defer logs.Close()

	var output, diagnostics bytes.Buffer

	if _, err := stdcopy.StdCopy(&output, &diagnostics, io.LimitReader(logs, 1<<20)); err != nil {
		return nil, fmt.Errorf("read container output: %w", err)
	}

	if code != 0 {
		// The output can quote the configuration, so only the log of this machine receives it.
		docker.options.Logger.Error("A program of the component failed.", "code", code, "output", diagnostics.String())

		return nil, fmt.Errorf("the program ended with code %d", code)
	}

	return output.Bytes(), nil
}

// Launch leaves the container to the engine, whose restart policy keeps it running.
func (docker *Docker) Launch(context.Context) error {
	return nil
}

// Stage pulls the image by its digest, so the registry cannot substitute another.
func (docker *Docker) Stage(ctx context.Context, manifest update.Manifest) (string, error) {
	image, err := docker.choose(manifest)

	if err != nil {
		return "", &fault{"artifact_missing", "The release has no image for this component.", err}
	}

	reference := docker.options.repository + "@" + image
	response, err := docker.engine.ImagePull(ctx, reference, client.ImagePullOptions{})

	if err != nil {
		return "", fmt.Errorf("%w: pull %s: %w", update.ErrUnavailable, reference, err)
	}

	defer response.Close()

	if err := response.Wait(ctx); err != nil {
		return "", fmt.Errorf("%w: pull %s: %w", update.ErrUnavailable, reference, err)
	}

	version, err := docker.introduce(ctx, reference)

	if err != nil {
		return "", &fault{"start_failed", "The new image does not run on this machine.", err}
	}

	if version != manifest.Version {
		return "", &fault{"release_refused", "The new image gives another version than its release.", nil}
	}

	return reference, nil
}

func (docker *Docker) choose(manifest update.Manifest) (string, error) {
	official := update.AgentImage

	if docker.options.Component == update.ComponentServer {
		official = update.ServerImage
	}

	image, err := manifest.FindImage(official)

	return image.Digest, err
}

// Stop ends whichever containers run. The engine does not start a stopped container again by itself.
func (docker *Docker) Stop(ctx context.Context) error {
	filters := client.Filters{}.Add("label", LabelUpdater+"="+docker.options.Name)
	listed, err := docker.engine.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})

	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}

	patience := 90

	for _, item := range listed.Items {
		if _, err := docker.engine.ContainerStop(ctx, item.ID, client.ContainerStopOptions{Timeout: &patience}); err != nil {
			return fmt.Errorf("stop container: %w", err)
		}
	}

	return nil
}

// Begin sets the previous container aside under another name and creates one that differs only in its image.
func (docker *Docker) Begin(ctx context.Context, move Move) error {
	next, previous, err := docker.find(ctx, move.To)

	if err != nil {
		return err
	}

	if previous == nil {
		return errors.New("the container of the previous version is missing")
	}

	name := strings.TrimSuffix(strings.TrimPrefix(previous.Name, "/"), previousSuffix)

	if next == nil {
		if err := docker.rename(ctx, previous, name+previousSuffix); err != nil {
			return err
		}

		if err := docker.trip("renamed"); err != nil {
			return err
		}

		options, err := docker.derive(ctx, previous, move.Artifact)

		if err != nil {
			return err
		}

		options.Name = name
		options.Config.Labels[labelVersion] = move.To

		created, err := docker.engine.ContainerCreate(ctx, options)

		if err != nil {
			return fmt.Errorf("create the new container: %w", err)
		}

		if err := docker.trip("created"); err != nil {
			return err
		}

		next = &container.InspectResponse{ID: created.ID}
	}

	if _, err := docker.engine.ContainerStart(ctx, next.ID, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start the new container: %w", err)
	}

	return nil
}

func (docker *Docker) rename(ctx context.Context, item *container.InspectResponse, name string) error {
	if item.Name == "/"+name {
		return nil
	}

	if _, err := docker.engine.ContainerRename(ctx, item.ID, client.ContainerRenameOptions{NewName: name}); err != nil {
		return fmt.Errorf("rename container: %w", err)
	}

	return nil
}

// derive repeats the configuration of a container. What the container only inherited from its image is left out, so
// that the new image can change it.
func (docker *Docker) derive(
	ctx context.Context, item *container.InspectResponse, image string,
) (client.ContainerCreateOptions, error) {
	inherited, err := docker.engine.ImageInspect(ctx, item.Image)

	if err != nil {
		return client.ContainerCreateOptions{}, fmt.Errorf("inspect the previous image: %w", err)
	}

	settings := *item.Config
	settings.Image = image
	settings.Labels = maps.Clone(item.Config.Labels)

	if settings.Labels == nil {
		settings.Labels = map[string]string{}
	}

	delete(settings.Labels, labelVersion)

	// The engine derives this name from the ID of the container.
	if strings.HasPrefix(item.ID, settings.Hostname) {
		settings.Hostname = ""
	}

	if defaults := inherited.Config; defaults != nil {
		settings.Env = slices.DeleteFunc(slices.Clone(settings.Env), func(entry string) bool {
			return slices.Contains(defaults.Env, entry)
		})

		maps.DeleteFunc(settings.Labels, func(name string, value string) bool { return defaults.Labels[name] == value })

		if slices.Equal(settings.Cmd, defaults.Cmd) && slices.Equal(settings.Entrypoint, defaults.Entrypoint) {
			settings.Cmd = nil
		}

		if slices.Equal(settings.Entrypoint, defaults.Entrypoint) {
			settings.Entrypoint = nil
		}

		if settings.User == defaults.User {
			settings.User = ""
		}

		if settings.WorkingDir == defaults.WorkingDir {
			settings.WorkingDir = ""
		}

		if settings.StopSignal == defaults.StopSignal {
			settings.StopSignal = ""
		}
	}

	host := *item.HostConfig
	host.Binds = slices.Clone(host.Binds)

	// A volume that nobody named would otherwise be replaced by an empty one.
	for _, mounted := range item.Mounts {
		named := slices.ContainsFunc(host.Mounts, func(known mount.Mount) bool {
			return known.Target == mounted.Destination
		})

		bound := slices.ContainsFunc(host.Binds, func(known string) bool {
			return strings.Contains(known+":", ":"+mounted.Destination+":")
		})

		if mounted.Type == "volume" && !named && !bound {
			host.Binds = append(host.Binds, mounted.Name+":"+mounted.Destination)
		}
	}

	return client.ContainerCreateOptions{
		Config: &settings, HostConfig: &host, NetworkingConfig: connect(item),
	}, nil
}

// connect keeps the networks of a container, and not the addresses that the engine gave it there.
func connect(item *container.InspectResponse) *network.NetworkingConfig {
	endpoints := make(map[string]*network.EndpointSettings)

	if item.NetworkSettings == nil || item.HostConfig.NetworkMode.IsHost() || item.HostConfig.NetworkMode.IsNone() {
		return nil
	}

	for name, endpoint := range item.NetworkSettings.Networks {
		endpoints[name] = &network.EndpointSettings{
			IPAMConfig: endpoint.IPAMConfig, Links: endpoint.Links, DriverOpts: endpoint.DriverOpts,
			GwPriority: endpoint.GwPriority,
			Aliases: slices.DeleteFunc(slices.Clone(endpoint.Aliases), func(alias string) bool {
				return strings.HasPrefix(item.ID, alias)
			}),
		}
	}

	return &network.NetworkingConfig{EndpointsConfig: endpoints}
}

// Settle records the new image for the operator's own tools and removes the previous container. Its image stays.
func (docker *Docker) Settle(ctx context.Context, move Move) error {
	next, previous, err := docker.find(ctx, move.To)

	if err != nil {
		return err
	}

	if next == nil {
		if err := docker.Begin(ctx, move); err != nil {
			return err
		}

		if next, previous, err = docker.find(ctx, move.To); err != nil {
			return err
		}
	}

	if _, err := docker.engine.ContainerStart(ctx, next.ID, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start the new container: %w", err)
	}

	if docker.options.Settings != "" {
		_, digest, _ := strings.Cut(move.Artifact, "@")
		variable := "RUNTIME_" + strings.ToUpper(string(docker.options.Component)) + "_IMAGE"

		if err := record(docker.options.Settings, variable, docker.options.repository+":"+move.To+"@"+digest); err != nil {
			return err
		}
	}

	if err := docker.trip("recorded"); err != nil {
		return err
	}

	if previous == nil {
		return nil
	}

	if _, err := docker.engine.ContainerRemove(ctx, previous.ID, client.ContainerRemoveOptions{}); err != nil {
		return fmt.Errorf("remove the previous container: %w", err)
	}

	return nil
}

// record sets one variable of a Compose project and preserves every other byte of the file.
func record(path string, variable string, value string) error {
	content, err := os.ReadFile(path)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the settings of the Compose project: %w", err)
	}

	mode := fs.FileMode(0o600)

	info, err := os.Stat(path)

	if err == nil {
		mode = info.Mode().Perm()
	} else if info, err = os.Stat(filepath.Dir(path)); err != nil {
		return fmt.Errorf("find the directory of the Compose project: %w", err)
	}

	entry := variable + "=" + value
	lines := strings.Split(string(content), "\n")
	replaced := false

	for index, line := range lines {
		name, _, found := strings.Cut(line, "=")

		if found && strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "export ")) == variable {
			lines[index] = entry
			replaced = true
		}
	}

	if !replaced {
		if lines[len(lines)-1] == "" {
			lines = append(lines[:len(lines)-1], entry, "")
		} else {
			lines = append(lines, entry, "")
		}
	}

	changed := []byte(strings.Join(lines, "\n"))

	if bytes.Equal(changed, content) {
		return nil
	}

	if err := update.WriteFile(path, changed, mode); err != nil {
		return err
	}

	// The updater is root in its container, and the file has to remain that of the person who wrote it.
	return bestow(path, info)
}

// Return removes the new container and starts the previous one under its own name.
func (docker *Docker) Return(ctx context.Context, move Move) error {
	next, previous, err := docker.find(ctx, move.To)

	if err != nil {
		return err
	}

	if previous == nil {
		return errors.New("the container of the previous version is missing")
	}

	if next != nil {
		docker.quote(ctx, next.ID)

		if _, err := docker.engine.ContainerRemove(ctx, next.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			return fmt.Errorf("remove the new container: %w", err)
		}
	}

	if err := docker.trip("removed"); err != nil {
		return err
	}

	name := strings.TrimSuffix(strings.TrimPrefix(previous.Name, "/"), previousSuffix)

	if err := docker.rename(ctx, previous, name); err != nil {
		return err
	}

	if _, err := docker.engine.ContainerStart(ctx, previous.ID, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start the previous container: %w", err)
	}

	return nil
}

// quote keeps the last output of a failed container, which would otherwise disappear with it. Only the log of this
// machine receives it.
func (docker *Docker) quote(ctx context.Context, id string) {
	logs, err := docker.engine.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: "50",
	})

	if err != nil {
		docker.options.Logger.Warn("The output of the failed version could not be read.", "error", err)

		return
	}

	defer logs.Close()

	var output bytes.Buffer

	if _, err := stdcopy.StdCopy(&output, &output, io.LimitReader(logs, 1<<20)); err != nil {
		docker.options.Logger.Warn("The output of the failed version could not be read.", "error", err)
	}

	docker.options.Logger.Error("The new version failed. Its last output follows.", "output", output.String())
}

// Execute runs a version once with the environment, mounts, and networks of the component, and without its ports.
func (docker *Docker) Execute(
	ctx context.Context, move Move, version string, arguments ...string,
) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, executing)

	defer cancel()

	_, previous, err := docker.find(ctx, move.To)

	if err != nil {
		return nil, err
	}

	if previous == nil {
		return nil, errors.New("the container of the previous version is missing")
	}

	image := previous.Image

	if version == move.To {
		image = move.Artifact
	}

	options, err := docker.derive(ctx, previous, image)

	if err != nil {
		return nil, err
	}

	options.Config.Cmd = arguments
	options.Config.Labels = nil
	options.Config.ExposedPorts = nil
	options.HostConfig.PortBindings = nil
	options.HostConfig.PublishAllPorts = false
	options.HostConfig.RestartPolicy = container.RestartPolicy{}

	// Other containers must not find this one under the name of the component.
	if options.NetworkingConfig != nil {
		for _, endpoint := range options.NetworkingConfig.EndpointsConfig {
			endpoint.Aliases, endpoint.IPAMConfig = nil, nil
		}
	}

	return docker.once(limited, options)
}

// Running reports whether the newest container runs without having been restarted again and again.
func (docker *Docker) Running(ctx context.Context) (bool, error) {
	filters := client.Filters{}.Add("label", LabelUpdater+"="+docker.options.Name)
	listed, err := docker.engine.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})

	if err != nil {
		return false, fmt.Errorf("list containers: %w", err)
	}

	for _, item := range listed.Items {
		found, err := docker.engine.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{})

		if err != nil {
			return false, fmt.Errorf("inspect container: %w", err)
		}

		state := found.Container.State

		if state != nil && state.Running && !state.Restarting && found.Container.RestartCount < 3 {
			return true, nil
		}
	}

	return false, nil
}
