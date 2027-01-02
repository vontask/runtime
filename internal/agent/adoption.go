package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
)

// replaced ends the name of a container that another agent created and that is about to be removed.
const replaced = "-replaced"

// Adopter is implemented by a provider that declares the adoption capability. Nothing calls Adopt except an operator's
// own command.
type Adopter interface {
	// Strays lists objects that were made for an instance and that the attached agent does not control.
	Strays(ctx context.Context) ([]Stray, error)

	// Adopt makes the attached agent the owner of one object. It refuses anything it cannot take over whole.
	Adopt(ctx context.Context, claim Claim) error
}

// Stray is an object that no agent on this machine is known to control.
type Stray struct {
	Instance string

	// Object is the provider's own name for it.
	Object string

	// Owner is the ID of the agent that created it.
	Owner string

	Name string

	State protocol.State
}

// Claim names what an operator wants to adopt.
type Claim struct {
	Instance string

	// Object may be empty when only one belongs to the instance.
	Object string

	// Directory is where the agent keeps the instance's live files, unless the provider decides that.
	Directory string
}

// Strays lists containers of other agents.
func (docker *Docker) Strays(ctx context.Context) ([]Stray, error) {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance))

	if err != nil {
		return nil, err
	}

	var strays []Stray

	for _, item := range items {
		if !docker.foreign(item.Labels) {
			continue
		}

		stray := Stray{
			Instance: item.Labels[labelInstance],
			Object:   item.ID[:min(len(item.ID), 12)],
			Owner:    item.Labels[labelOwner],
			State:    protocol.StateStopped,
		}

		if item.State == container.StateRunning {
			stray.State = protocol.StateRunning
		}

		if len(item.Names) > 0 {
			stray.Name = strings.TrimPrefix(item.Names[0], "/")
		}

		strays = append(strays, stray)
	}

	return strays, nil
}

// Adopt replaces another agent's container with an equal one that carries the attached agent's label, because labels
// cannot be changed. The application is interrupted for as long as that takes. Its files stay where they are, so they
// must already be in this agent's directory. An interrupted call can be repeated.
func (docker *Docker) Adopt(ctx context.Context, claim Claim) error {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+claim.Instance))

	if err != nil {
		return err
	}

	var foreign []string

	owned := false

	for _, item := range items {
		if !docker.foreign(item.Labels) {
			owned = true
		} else if strings.HasPrefix(item.ID, claim.Object) {
			foreign = append(foreign, item.ID)
		}
	}

	if len(foreign) != 1 {
		return fmt.Errorf("%d containers of other agents match, and exactly one must", len(foreign))
	}

	result, err := docker.engine.ContainerInspect(ctx, foreign[0], client.ContainerInspectOptions{})

	if err != nil {
		return fmt.Errorf("inspect container: %w", err)
	}

	existing := result.Container

	if existing.Config == nil || existing.HostConfig == nil || existing.State == nil {
		return errors.New("the engine did not describe the container")
	}

	for _, mounted := range existing.HostConfig.Mounts {
		if filepath.Clean(mounted.Source) != filepath.Clean(claim.Directory) {
			return fmt.Errorf("the container uses files in %s, so move them to %s first",
				mounted.Source, claim.Directory)
		}
	}

	if !owned {
		if err := docker.replace(ctx, existing); err != nil {
			return err
		}
	}

	// Until the old one is gone, its restart policy says whether the application should run.
	running := existing.HostConfig.RestartPolicy.Name == container.RestartPolicyUnlessStopped

	if _, err := docker.engine.ContainerStop(ctx, existing.ID, client.ContainerStopOptions{}); err != nil {
		return fmt.Errorf("stop container: %w", err)
	}

	if running {
		if err := docker.Start(ctx, claim.Instance); err != nil {
			return err
		}
	}

	return docker.erase(ctx, existing.ID)
}

// replace creates the new container beside the old one, which only loses its name.
func (docker *Docker) replace(ctx context.Context, existing container.InspectResponse) error {
	name := strings.TrimSuffix(strings.TrimPrefix(existing.Name, "/"), replaced)

	if !strings.HasSuffix(existing.Name, replaced) {
		options := client.ContainerRenameOptions{NewName: name + replaced}

		if _, err := docker.engine.ContainerRename(ctx, existing.ID, options); err != nil {
			return fmt.Errorf("rename container: %w", err)
		}
	}

	settings := *existing.Config
	settings.Hostname = ""
	settings.Labels = maps.Clone(existing.Config.Labels)
	settings.Labels[labelOwner] = docker.owner

	host := *existing.HostConfig
	host.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyDisabled}

	options := client.ContainerCreateOptions{Config: &settings, HostConfig: &host, Name: name}

	if _, err := docker.engine.ContainerCreate(ctx, options); err != nil {
		return fmt.Errorf("create container: %w", err)
	}

	return nil
}

// receipt is the note that an operator's command leaves for the running agent, which owns the journal.
type receipt struct {
	Instance string `json:"instance"`

	Provider string `json:"provider"`
}

// Adoption is one agent's data directory as an operator's command sees it. The agent may be running.
type Adoption struct {
	directory string
	provider  Provider
}

// NewAdoption attaches provider to the agent that owns the directory, which must have enrolled.
func NewAdoption(directory string, provider Provider) (*Adoption, error) {
	directory, err := filepath.Abs(directory)

	if err != nil {
		return nil, err
	}

	var stored credentials

	if err := readRecord(filepath.Join(directory, "identity.json"), &stored); err != nil {
		return nil, fmt.Errorf("read the agent's identity: %w", err)
	}

	if stored.Identity.AgentID == "" {
		return nil, errors.New("this machine has not been added yet")
	}

	if _, able := provider.(Adopter); !able {
		return nil, fmt.Errorf("provider %s: %w", provider.Name(), ErrUnsupported)
	}

	provider.Attach(stored.Identity.AgentID)

	return &Adoption{directory: directory, provider: provider}, nil
}

// List returns every object that could be adopted.
func (adoption *Adoption) List(ctx context.Context) ([]Stray, error) {
	return adoption.provider.(Adopter).Strays(ctx)
}

// Take adopts one object and leaves a note for the running agent.
func (adoption *Adoption) Take(ctx context.Context, instance, object string) error {
	if !identifier.MatchString(instance) {
		return errors.New("the instance ID is invalid")
	}

	directory := filepath.Join(adoption.directory, "adoptions")

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}

	err := adoption.provider.(Adopter).Adopt(ctx, Claim{
		Instance:  instance,
		Object:    object,
		Directory: filepath.Join(adoption.directory, "instances", instance, "files"),
	})

	if err != nil {
		return err
	}

	name := time.Now().UTC().Format(stamp) + "-" + instance + ".json"
	note := receipt{Instance: instance, Provider: adoption.provider.Name()}

	if err := writeRecord(filepath.Join(directory, name), note); err != nil {
		return fmt.Errorf("the object was adopted, but recording that failed: %w", err)
	}

	return nil
}

// acknowledge moves the notes of finished adoptions into the journal.
func (agent *Agent) acknowledge() {
	directory := filepath.Join(agent.settings.Directory, "adoptions")
	entries, err := os.ReadDir(directory)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		agent.logger.Error("Reading adoptions failed and will be retried.", "error", err)
	}

	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		var note receipt

		path := filepath.Join(directory, entry.Name())
		err := readRecord(path, &note)

		if err == nil && identifier.MatchString(note.Instance) {
			agent.logger.Info("An operator adopted an instance.",
				"instance", note.Instance, "provider", note.Provider)

			agent.note(protocol.Record{
				Action: protocol.ActionAdopt, Phase: protocol.PhaseObserved, InstanceID: note.Instance,
			}, essential)
		}

		if err := os.Remove(path); err != nil {
			agent.logger.Error("Removing a recorded adoption failed.", "error", err)
		}
	}
}
