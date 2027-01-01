package resolve

import (
	"maps"
	"regexp"
	"strconv"
	"strings"

	"github.com/vontask/runtime/internal/release"
)

// PanelPrefix precedes the reserved names of values in the units and with the special cases of Pterodactyl and Pelican.
const PanelPrefix = "runtime.panel."

const (
	// PanelUUID is the identity that the application knows: the one chosen for the instance, or else its own UUID.
	PanelUUID = PanelPrefix + "uuid"

	// PanelPort is the port on which the application has to listen for its primary workload port, or zero.
	PanelPort = PanelPrefix + "port"

	// PanelMemory is the memory limit in MiB. Zero means unlimited, as for the limits below.
	PanelMemory = PanelPrefix + "memory"

	// PanelSwap is the swap allowed beside the memory in MiB. Zero allows none, and -1 sets no limit.
	PanelSwap = PanelPrefix + "swap"

	// PanelDisk is the disk limit in MiB.
	PanelDisk = PanelPrefix + "disk"

	// PanelProcessor is the processor limit in percent of one processor.
	PanelProcessor = PanelPrefix + "cpu"

	// PanelWeight is the share of disk time, from 10 to 1000.
	PanelWeight = PanelPrefix + "io"

	// PanelTimezone is the time zone of the machine.
	PanelTimezone = PanelPrefix + "timezone"

	// PanelLocation is the agent's label location, or empty.
	PanelLocation = PanelPrefix + "location"
)

// PanelAddress is where an application listens. The engine publishes its ports on every address of the machine, which a
// panel calls an allocation on this address, and no address of the machine exists inside the container.
const PanelAddress = "0.0.0.0"

const startupVariable = "STARTUP"

var panelNames = []string{
	PanelProcessor, PanelDisk, PanelWeight, PanelLocation, PanelMemory, PanelPort, PanelSwap, PanelTimezone, PanelUUID,
}

// bare is an argument that a shell reads as it is written.
var bare = regexp.MustCompile(`^[A-Za-z0-9_./:=,@%+-]+$`)

// PanelEnvironment returns the variables that the panels give to every server, except STARTUP, which depends on the
// application. Every value is safe to show.
func PanelEnvironment() map[string]string {
	refer := func(name string) string { return "${" + name + "}" }

	return map[string]string{
		"TZ":                refer(PanelTimezone),
		"SERVER_IP":         PanelAddress,
		"SERVER_PORT":       refer(PanelPort),
		"SERVER_MEMORY":     refer(PanelMemory),
		"P_SERVER_UUID":     refer(PanelUUID),
		"P_SERVER_LOCATION": refer(PanelLocation),

		// Nobody can add a port to an instance besides those of its workload.
		"P_SERVER_ALLOCATION_LIMIT": "0",
	}
}

// addPanelVariables writes the variables of the panels into the environments of a workload that asks for them. A value
// that the configuration sets stays, also an empty one.
func addPanelVariables(workload release.Workload) release.Workload {
	if !workload.PanelVariables {
		return workload
	}

	workload.PanelVariables = false

	supplied := PanelEnvironment()

	if len(workload.Command) > 0 {
		supplied[startupVariable] = quoteStartup(workload.Command)
	}

	// The installation of a panel receives what the server does, including the server's own variables. Here a procedure
	// names those itself.
	workload.Environment = complete(workload.Environment, supplied)

	for _, procedure := range []**release.Procedure{&workload.Install, &workload.Upgrade} {
		if *procedure == nil {
			continue
		}

		changed := **procedure
		changed.Environment = complete(changed.Environment, supplied)
		*procedure = &changed
	}

	return workload
}

func complete(environment map[string]string, supplied map[string]string) map[string]string {
	merged := maps.Clone(supplied)

	maps.Copy(merged, environment)

	return merged
}

// quoteStartup writes a command as the line that a shell would run, which is how the panels store it.
func quoteStartup(command []string) string {
	words := make([]string, len(command))

	for index, word := range command {
		words[index] = word

		if !bare.MatchString(word) {
			words[index] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
	}

	return string(Escape([]byte(strings.Join(words, " "))))
}

func refersToPanel(references map[string][]string) bool {
	for name := range references {
		if strings.HasPrefix(name, PanelPrefix) {
			return true
		}
	}

	return false
}

// PanelValues returns everything below PanelPrefix that the workload itself decides. The caller adds the identity, the
// location, and the time zone.
func PanelValues(workload release.Workload) map[string]string {
	limits := workload.Limits
	memory := workload.MemoryLimit()
	swap := countMebibytes(limits.SwapBytes)
	weight := int64(limits.IOWeight)

	// An engine that does not limit memory does not limit swap either.
	if memory == 0 {
		swap = -1
	}

	if weight == 0 {
		weight = 500
	}

	processor := workload.ProcessorLimit()

	if processor > 0 {
		processor = max(1, processor/10)
	}

	return map[string]string{
		PanelPort:      strconv.Itoa(PrimaryPort(workload.Ports).Container),
		PanelMemory:    writeCount(countMebibytes(memory)),
		PanelSwap:      writeCount(swap),
		PanelDisk:      writeCount(countMebibytes(limits.DiskBytes)),
		PanelProcessor: writeCount(processor),
		PanelWeight:    writeCount(weight),
	}
}

// PrimaryPort returns the port named primary, or else the first one. Both panels call it the default allocation.
func PrimaryPort(ports []release.Port) release.Port {
	for _, port := range ports {
		if port.Name == "primary" {
			return port
		}
	}

	if len(ports) > 0 {
		return ports[0]
	}

	return release.Port{}
}

// countMebibytes never returns zero for a limit that exists, because zero means that there is none.
func countMebibytes(size int64) int64 {
	if size <= 0 {
		return 0
	}

	return max(1, size>>20)
}

func writeCount(count int64) string {
	return strconv.FormatInt(count, 10)
}
