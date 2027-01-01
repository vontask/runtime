package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// labelSubject takes the place of labelInstance on the container of a procedure, which must never be mistaken for
	// the application.
	labelSubject = "com.vontask.runtime.subject"

	labelProcedure = "com.vontask.runtime.procedure"

	labelRun = "com.vontask.runtime.run"
)

// Equip pulls the image of a procedure and refuses limits that the engine would only refuse later.
func (docker *Docker) Equip(ctx context.Context, spec Spec, procedure release.Procedure) error {
	if !release.ValidUser(procedure.User) {
		return fmt.Errorf("%w: the user of a procedure must be a numeric user or user:group", ErrWorkload)
	}

	if err := docker.admit(ctx, release.Workload{Limits: procedure.Limits}); err != nil {
		return err
	}

	return docker.acquire(ctx, spec, procedure.Image)
}

// Perform continues the container of the same run, if there is one, and removes those of other runs.
func (docker *Docker) Perform(
	ctx context.Context,
	spec Spec,
	run Run,
	tell func(line protocol.Line) error,
) (Ending, error) {
	items, err := docker.traces(ctx, spec.Instance, run.Name)

	if err != nil {
		return Ending{}, err
	}

	ending := Ending{}
	id := ""

	for _, item := range items {
		if id == "" && item.Labels[labelRun] == run.Key {
			id = item.ID
			ending.Resumed = item.State != container.StateCreated

			continue
		}

		if err := docker.erase(ctx, item.ID); err != nil {
			return ending, err
		}
	}

	if id == "" && run.Resume {
		return ending, errVanished
	}

	if id == "" {
		if id, err = docker.assemble(ctx, spec, run); err != nil {
			return ending, err
		}
	}

	if !ending.Resumed {
		if _, err := docker.engine.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
			return ending, fmt.Errorf("start the %s procedure: %w", run.Name, err)
		}
	}

	return docker.attend(ctx, id, ending, tell)
}

// attend passes the output on until the container has exited.
func (docker *Docker) attend(
	ctx context.Context,
	id string,
	ending Ending,
	tell func(line protocol.Line) error,
) (Ending, error) {
	options := client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Timestamps: true, Follow: true}
	output, err := docker.engine.ContainerLogs(ctx, id, options)

	if err != nil {
		return ending, fmt.Errorf("read the output of a procedure: %w", err)
	}

	// The exit code decides about the outcome, so output that cannot be read is only missing.
	_ = separateLog(output, tell)
	_ = output.Close()

	waiting := docker.engine.ContainerWait(ctx, id, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})

	select {
	case <-ctx.Done():
		return ending, ctx.Err()
	case err := <-waiting.Error:
		return ending, fmt.Errorf("wait for a procedure: %w", err)
	case <-waiting.Result:
	}

	result, err := docker.engine.ContainerInspect(ctx, id, client.ContainerInspectOptions{})

	if err != nil || result.Container.State == nil {
		return ending, errors.Join(errors.New("read the outcome of a procedure"), err)
	}

	ending.Code = result.Container.State.ExitCode
	ending.Exhausted = result.Container.State.OOMKilled

	return ending, nil
}

// assemble creates a container without ports, console, or restarts. It gets the restrictions of an application.
func (docker *Docker) assemble(ctx context.Context, spec Spec, run Run) (string, error) {
	procedure := run.Procedure
	name, err := docker.connect(ctx, spec)

	if err != nil {
		return "", err
	}

	settings := &container.Config{
		Image:      procedure.Image,
		User:       procedure.User,
		Entrypoint: procedure.Command[:1],
		Cmd:        procedure.Command[1:],
		WorkingDir: procedure.Mount,
		Labels: map[string]string{
			labelSubject: spec.Instance, labelProcedure: run.Name, labelRun: run.Key,
		},
	}

	if spec.Owner != "" {
		settings.Labels[labelOwner] = spec.Owner
	}

	for _, key := range slices.Sorted(maps.Keys(procedure.Environment)) {
		settings.Env = append(settings.Env, key+"="+procedure.Environment[key])
	}

	host := &container.HostConfig{
		NetworkMode:   container.NetworkMode(name),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		Mounts:        []mount.Mount{{Type: mount.TypeBind, Source: run.Directory, Target: procedure.Mount}},
		LogConfig:     engineLog,
		DNS:           docker.resolvers,
	}

	for _, volume := range run.Volumes {
		host.Mounts = append(host.Mounts, mount.Mount{
			Type: mount.TypeBind, Source: filepath.Join(spec.Storage, volume.Name), Target: volume.Mount,
		})
	}

	confined := release.Workload{Image: procedure.Image, User: procedure.User, Limits: procedure.Limits}

	if err := docker.isolate(ctx, Spec{Workload: confined}, host); err != nil {
		return "", err
	}

	confineResources(confined, host)

	created, err := docker.engine.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: settings, HostConfig: host, Name: containerName(spec) + "-" + run.Name,
	})

	if err != nil {
		return "", fmt.Errorf("create the %s procedure: %w", run.Name, err)
	}

	if err := inspectWarnings(confined, created.Warnings); err != nil {
		return "", errors.Join(err, docker.erase(ctx, created.ID))
	}

	return created.ID, nil
}

// Discard removes the containers of a procedure, or of every procedure when name is empty.
func (docker *Docker) Discard(ctx context.Context, instance, name string) error {
	items, err := docker.traces(ctx, instance, name)

	if err != nil {
		return err
	}

	for _, item := range items {
		if err := docker.erase(ctx, item.ID); err != nil {
			return err
		}
	}

	return nil
}

// traces lists the containers of procedures that this provider may change.
func (docker *Docker) traces(ctx context.Context, instance, name string) ([]container.Summary, error) {
	filters := client.Filters{}.Add("label", labelSubject+"="+instance)

	if name != "" {
		filters = filters.Add("label", labelProcedure+"="+name)
	}

	items, err := docker.find(ctx, filters)

	return slices.DeleteFunc(items, func(item container.Summary) bool { return docker.foreign(item.Labels) }), err
}

// request asks an application to stop through its own console, and waits as long as the engine would after a signal.
// Whatever remains is left to the engine.
func (docker *Docker) request(ctx context.Context, item container.Summary) error {
	const patience = 10

	line := item.Labels[labelStop]

	if line == "" || item.State != container.StateRunning {
		return nil
	}

	result, err := docker.engine.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{})

	if errdefs.IsNotFound(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("inspect container: %w", err)
	}

	grace := patience

	if config := result.Container.Config; config != nil && config.StopTimeout != nil {
		grace = *config.StopTimeout
	}

	scope, cancel := context.WithTimeout(ctx, time.Duration(grace)*time.Second)

	defer cancel()

	waiting := docker.engine.ContainerWait(scope, item.ID, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})

	// A console that does not accept the line must not keep the application from being stopped.
	if docker.write(scope, item.ID, line) != nil {
		return ctx.Err()
	}

	select {
	case <-scope.Done():
	//nolint:errcheck // Whatever ended the wait, the ordinary stop follows.
	case <-waiting.Error:
	case <-waiting.Result:
	}

	return ctx.Err()
}
