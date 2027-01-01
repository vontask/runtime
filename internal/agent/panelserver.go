package agent

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// panelMount is where Wings mounts every server's volume.
const panelMount = "/home/container"

// marker begins the external ID of every server that Runtime manages. The agent and the instance follow.
const marker = "runtime:"

const (
	statusInstalling = "installing"

	statusSuspended = "suspended"

	statusRestoring = "restoring_backup"
)

// errAllocation reports a port that the panel has not given to this node, or has given to another server.
var errAllocation = errors.New("the node has no free allocation")

// plain is what a startup command may hold. Images for panels read it with a shell and replace {{NAME}} in it, so
// anything that either would interpret is refused instead of quoted.
var plain = regexp.MustCompile(`^[A-Za-z0-9_./:=,@%+-]+$`)

// panelNode holds the fields that tell the two products apart, besides the ones a provider uses.
type panelNode struct {
	ID int `json:"id"`

	Location *int `json:"location_id"`

	Connect *int `json:"daemon_connect"`

	Maintenance bool `json:"maintenance_mode"`
}

type panelEgg struct {
	ID int `json:"id"`

	Image string `json:"docker_image"`

	Startup string `json:"startup"`

	Config struct {
		// Files is an object with a key for each file that Wings rewrites, or an empty list.
		Files json.RawMessage `json:"files"`
	} `json:"config"`

	Relationships struct {
		Variables *collection[panelVariable] `json:"variables"`
	} `json:"relationships"`
}

type panelVariable struct {
	Name string `json:"env_variable"`

	Fallback *string `json:"default_value"`
}

type panelAllocation struct {
	ID int `json:"id"`

	IP string `json:"ip"`

	Port int `json:"port"`

	Assigned bool `json:"assigned"`
}

type panelLimits struct {
	Memory int64 `json:"memory"`

	Swap int64 `json:"swap"`

	Disk int64 `json:"disk"`

	IO int64 `json:"io"`

	CPU int64 `json:"cpu"`

	Threads *string `json:"threads"`
}

type panelFeatures struct {
	Databases int `json:"databases"`

	Allocations int `json:"allocations"`

	Backups int `json:"backups"`
}

type panelServer struct {
	ID int `json:"id"`

	Mark string `json:"external_id"`

	UUID string `json:"uuid"`

	Name string `json:"name"`

	Description string `json:"description"`

	Status string `json:"status"`

	Limits panelLimits `json:"limits"`

	Features panelFeatures `json:"feature_limits"`

	User int `json:"user"`

	Node int `json:"node"`

	Allocation int `json:"allocation"`

	Egg int `json:"egg"`

	Container struct {
		Startup string `json:"startup_command"`

		Image string `json:"image"`

		Environment map[string]any `json:"environment"`
	} `json:"container"`

	Relationships panelRelations `json:"relationships"`
}

type panelRelations struct {
	Allocations collection[panelAllocation] `json:"allocations"`
}

// UnmarshalJSON accepts the empty list that a panel sends instead of an object when nothing is included.
func (relations *panelRelations) UnmarshalJSON(content []byte) error {
	type plainRelations panelRelations

	if string(content) == "[]" {
		return nil
	}

	return json.Unmarshal(content, (*plainRelations)(relations))
}

// fitting is everything about a server that a release decides.
type fitting struct {
	Image string `json:"image"`

	Startup string `json:"startup"`

	Environment map[string]string `json:"environment"`

	// Memory is in MiB, and CPU in percent of one processor. Zero means no limit.
	Memory int64 `json:"memory"`

	CPU int64 `json:"cpu"`

	Allocation int `json:"allocation"`
}

// differences names what no longer matches. The names are safe to show, unlike the values.
func (wanted fitting) differences(actual fitting) []string {
	var names []string

	for _, candidate := range []struct {
		name string

		equal bool
	}{
		{"image", wanted.Image == actual.Image},
		{"startup command", wanted.Startup == actual.Startup},
		{"environment", maps.Equal(wanted.Environment, actual.Environment)},
		{"memory limit", wanted.Memory == actual.Memory},
		{"processor limit", wanted.CPU == actual.CPU},
		{"primary allocation", wanted.Allocation == actual.Allocation},
	} {
		if !candidate.equal {
			names = append(names, candidate.name)
		}
	}

	return names
}

// fitted reads what a server has now. Only variables of the egg count, because the panel adds its own.
func (server panelServer) fitted(egg panelEgg) fitting {
	environment := make(map[string]string)

	for name := range egg.defaults() {
		environment[name] = ""

		if value := server.Container.Environment[name]; value != nil {
			environment[name] = fmt.Sprint(value)
		}
	}

	return fitting{
		Image:       server.Container.Image,
		Startup:     server.Container.Startup,
		Environment: environment,
		Memory:      server.Limits.Memory,
		CPU:         server.Limits.CPU,
		Allocation:  server.Allocation,
	}
}

func (server panelServer) allocations() []panelAllocation {
	return server.Relationships.Allocations.items()
}

// defaults returns the value of every variable the egg defines.
func (egg panelEgg) defaults() map[string]string {
	values := make(map[string]string)

	if egg.Relationships.Variables == nil {
		return values
	}

	for _, variable := range egg.Relationships.Variables.items() {
		values[variable.Name] = ""

		if variable.Fallback != nil {
			values[variable.Name] = *variable.Fallback
		}
	}

	return values
}

// checkSupplied refuses another value for a variable that Wings sets itself. It needs the release as written, because a
// rendered one no longer shows where a value came from.
func (egg panelEgg) checkSupplied(workload release.Workload) error {
	known := egg.defaults()

	for name, usual := range resolve.PanelEnvironment() {
		value, set := workload.Environment[name]

		if _, exists := known[name]; set && !exists && value != usual {
			return fmt.Errorf("%w: the panel sets the environment variable %s itself", ErrWorkload, name)
		}
	}

	return nil
}

// admits refuses a release that this egg would change or drop without saying so.
func (egg panelEgg) admits(manifest release.Manifest) error {
	known := egg.defaults()
	supplied := resolve.PanelEnvironment()

	for _, name := range slices.Sorted(maps.Keys(manifest.Workload.Environment)) {
		if _, exists := supplied[name]; exists {
			continue
		}

		if _, exists := known[name]; !exists {
			return fmt.Errorf("%w: the egg does not define the environment variable %s", ErrWorkload, name)
		}
	}

	var rewritten map[string]json.RawMessage

	// An egg without such files has an empty list here, which is not an object.
	if bytes.HasPrefix(egg.Config.Files, []byte("{")) {
		if err := json.Unmarshal(egg.Config.Files, &rewritten); err != nil {
			return fmt.Errorf("read the files that the egg makes the panel rewrite: %w", err)
		}
	}

	for _, file := range manifest.Files {
		for name := range rewritten {
			if strings.EqualFold(strings.TrimPrefix(name, "/"), file.Path) {
				return fmt.Errorf("%w: the egg makes the panel rewrite %s, so it cannot be managed", ErrWorkload, file.Path)
			}
		}
	}

	return nil
}

// fit returns the settings that a rendered workload needs.
func (egg panelEgg) fit(workload release.Workload, places []place) fitting {
	environment := egg.defaults()

	for name, value := range workload.Environment {
		// What the egg does not define is a variable that Wings sets itself.
		if _, exists := environment[name]; exists {
			environment[name] = value
		}
	}

	wanted := fitting{
		Image:       workload.Image,
		Startup:     cmp.Or(strings.Join(workload.Command, " "), egg.Startup),
		Environment: environment,
		Memory:      (workload.Resources.MemoryBytes + 1<<20 - 1) >> 20,
		CPU:         (workload.Resources.CPUMillis + 9) / 10,
	}

	if len(places) > 0 {
		wanted.Allocation = places[0].Allocation
	}

	return wanted
}

// checkPanel refuses every workload setting that no panel can represent.
func checkPanel(manifest release.Manifest) error {
	workload := manifest.Workload

	if workload.Image == "" || !plain.MatchString(workload.Image) {
		return fmt.Errorf("%w: an image is required", ErrWorkload)
	}

	if workload.Mount != panelMount {
		return fmt.Errorf("%w: a panel mounts files only at %s", ErrWorkload, panelMount)
	}

	if workload.User != "" {
		return fmt.Errorf("%w: a panel does not let a release choose the user", ErrWorkload)
	}

	for index, argument := range workload.Command {
		if !plain.MatchString(argument) {
			return fmt.Errorf("%w: a panel cannot pass argument %d of the command unchanged", ErrWorkload, index+1)
		}
	}

	for _, port := range workload.Ports {
		if _, err := convertPort(port); err != nil {
			return err
		}
	}

	if err := checkSecrets(manifest); err != nil {
		return err
	}

	return checkReadiness(workload)
}

// checkPorts refuses a translation between two ports. It needs the release as written, because a rendered one no longer
// shows whether the application is told its port.
func checkPorts(workload release.Workload) error {
	for _, port := range workload.Ports {
		if port.Host != 0 && port.Host != port.Container && !learnsPort(workload, port.Name) {
			return fmt.Errorf("%w: port %q must be the same inside and outside, because a panel cannot translate it",
				ErrWorkload, port.Name)
		}
	}

	return nil
}

// checkSecrets keeps secrets out of variables, which the panel stores and shows to everyone with access to a server.
func checkSecrets(manifest release.Manifest) error {
	secret := make(map[string]bool)

	for _, variable := range manifest.Variables {
		secret[variable.Name] = variable.Secret != nil
	}

	for _, name := range slices.Sorted(maps.Keys(manifest.Workload.Environment)) {
		for _, reference := range resolve.Scan([]byte(manifest.Workload.Environment[name])) {
			if secret[reference.Name] {
				return fmt.Errorf("%w: the panel would show the secret in environment variable %s, so put it in a file",
					ErrWorkload, name)
			}
		}
	}

	return nil
}

// learnsPort reports whether the application is told its port, so that the port may differ from the one it usually has.
func learnsPort(workload release.Workload, port string) bool {
	primary := resolve.PrimaryPort(workload.Ports).Name == port

	for _, text := range workload.Environment {
		for _, reference := range resolve.Scan([]byte(text)) {
			if reference.Name == resolve.PortPrefix+port || (primary && reference.Name == resolve.PanelPort) {
				return true
			}
		}
	}

	return false
}

// place is the allocation that serves one named port.
type place struct {
	Name string `json:"name"`

	Allocation int `json:"allocation"`

	IP string `json:"ip"`

	Port int `json:"port"`
}

// settlePorts chooses an allocation for every port, preferring what the server already has. The second result lists the
// allocations that it still needs.
func settlePorts(
	workload release.Workload,
	previous []place,
	held []panelAllocation,
	free []panelAllocation,
) ([]place, []int, error) {
	var added []int

	taken := make(map[int]bool)
	places := make([]place, 0, len(workload.Ports))

	for index, port := range workload.Ports {
		// One allocation carries both protocols.
		if twin := slices.IndexFunc(workload.Ports[:index], func(other release.Port) bool {
			return other.Container == port.Container && other.Host == port.Host && other.Protocol != port.Protocol
		}); twin >= 0 {
			shared := places[twin]
			shared.Name = port.Name
			places = append(places, shared)

			continue
		}

		var wanted []func(panelAllocation) bool

		exactly := func(number int) func(panelAllocation) bool {
			return func(candidate panelAllocation) bool { return candidate.Port == number }
		}

		if port.Host == 0 && learnsPort(workload, port.Name) {
			for _, earlier := range previous {
				if earlier.Name == port.Name {
					wanted = append(wanted, func(candidate panelAllocation) bool { return candidate.ID == earlier.Allocation })
				}
			}

			wanted = append(wanted, exactly(port.Container), func(panelAllocation) bool { return true })
		} else {
			wanted = append(wanted, exactly(cmp.Or(port.Host, port.Container)))
		}

		chosen, fresh := chooseAllocation(wanted, taken, held, free)

		if chosen == nil {
			return nil, nil, fmt.Errorf("%w for port %q (%d)", errAllocation, port.Name, cmp.Or(port.Host, port.Container))
		}

		if fresh {
			added = append(added, chosen.ID)
		}

		taken[chosen.ID] = true
		places = append(places, place{Name: port.Name, Allocation: chosen.ID, IP: chosen.IP, Port: chosen.Port})
	}

	return places, added, nil
}

// chooseAllocation goes through the wishes in order and looks at the server's own allocations first.
func chooseAllocation(
	wanted []func(panelAllocation) bool,
	taken map[int]bool,
	held []panelAllocation,
	free []panelAllocation,
) (*panelAllocation, bool) {
	for _, accepts := range wanted {
		for fresh, candidates := range [][]panelAllocation{held, free} {
			for _, candidate := range candidates {
				if !taken[candidate.ID] && accepts(candidate) && (fresh == 0 || !candidate.Assigned) {
					return &candidate, fresh == 1
				}
			}
		}
	}

	return nil, false
}
