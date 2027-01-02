package agent

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	metering = 30 * time.Second

	// weighing is longer because it reads every directory entry of every instance.
	weighing = 5 * time.Minute

	// weightLimit bounds the entries counted for one instance. The size of a larger one is unknown, never an estimate.
	weightLimit = 500_000

	// staleness is the age at which a measurement is no longer reported.
	staleness = 2 * time.Minute
)

// virtual lists the names of interfaces whose traffic also crosses a physical one, or never leaves the machine.
var virtual = []string{
	"lo", "docker", "br-", "veth", "virbr", "vnet", "cni", "flannel", "cali", "tun", "tap", "wg", "vEthernet", "isatap",
	"utun", "bridge",
}

// Metered is implemented by a provider that can measure its instances.
type Metered interface {
	// Measure returns a sample for every running instance it could read. An instance without one is unknown.
	Measure(ctx context.Context) (map[string]Sample, error)
}

// Sample holds what an instance has used since its process started. A nil value cannot be measured.
type Sample struct {
	// Process changes when the counters start again.
	Process string

	// Taken is the time on the clock of whatever counted. It is compared only with other samples of the instance.
	Taken time.Time

	// Processor is the processor time used.
	Processor *time.Duration

	Memory *int64

	Received *int64

	Sent *int64
}

// weight is the size of an instance's files and volumes.
type weight struct {
	bytes int64

	taken moment
}

// meter keeps the latest measurements, so that a report never waits for one.
type meter struct {
	mutex sync.Mutex

	// machine and samples hold the counters that the next rates are calculated from.
	machine Sample

	samples map[string]Sample

	weights map[string]weight

	// volumes holds the size of every volume of a removed instance.
	volumes map[string]map[string]*int64

	usages []protocol.Usage

	taken moment
}

// gauge measures the machine and every instance until ctx ends.
func (agent *Agent) gauge(ctx context.Context) {
	for {
		agent.sample(ctx)

		if !pause(ctx, agent.clock, metering) {
			return
		}
	}
}

// weigh keeps the size of every instance's files.
func (agent *Agent) weigh(ctx context.Context) {
	for {
		weights := make(map[string]weight)

		for _, item := range agent.snapshot() {
			if ctx.Err() != nil {
				return
			}

			directory, err := agent.trace(ctx, item)

			if err != nil {
				continue
			}

			bytes, err := sumFiles(ctx, directory, weightLimit)

			if err != nil {
				continue
			}

			sizes, err := agent.survey(ctx, item.id)

			for _, size := range sizes {
				if size == nil {
					err = errors.New("a volume could not be measured")

					break
				}

				bytes += *size
			}

			if err == nil {
				weights[item.id] = weight{bytes: bytes, taken: mark(agent.clock)}
			}
		}

		volumes := agent.appraise(ctx)

		agent.meter.mutex.Lock()

		agent.meter.weights = weights
		agent.meter.volumes = volumes

		agent.meter.mutex.Unlock()

		if !pause(ctx, agent.clock, weighing) {
			return
		}
	}
}

// appraise measures the volumes that removed instances left.
func (agent *Agent) appraise(ctx context.Context) map[string]map[string]*int64 {
	left, err := agent.leftovers()

	if err != nil {
		agent.logger.Error("Looking for retained data failed.", "error", err)
	}

	volumes := make(map[string]map[string]*int64, len(left))

	for _, kept := range left {
		if sizes, err := agent.survey(ctx, kept.InstanceID); err == nil {
			volumes[kept.InstanceID] = sizes
		}
	}

	return volumes
}

// trace returns where the files of an instance are, which some providers decide themselves.
func (agent *Agent) trace(ctx context.Context, item *instance) (string, error) {
	supplier, able := agent.providers[item.settlement().Provider].(Supplier)

	if !able {
		return item.directory, nil
	}

	scope, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	return supplier.Locate(scope, item.id)
}

func (agent *Agent) sample(ctx context.Context) {
	samples := make(map[string]Sample)

	for _, name := range slices.Sorted(maps.Keys(agent.providers)) {
		provider, able := agent.providers[name].(Metered)

		if !able {
			continue
		}

		scope, cancel := context.WithTimeout(ctx, observing)
		found, err := provider.Measure(scope)

		cancel()

		if err != nil && ctx.Err() == nil {
			agent.logger.Warn("What an instance runs with could not measure its instances.", "provider", name, "error", err)
		}

		maps.Copy(samples, found)
	}

	machine, usage := measureMachine(ctx, agent.settings.Directory)
	meter := agent.meter

	meter.mutex.Lock()

	defer meter.mutex.Unlock()

	usage.CPUMillis, usage.ReceivedRate, usage.SentRate = machine.since(meter.machine)

	usages := []protocol.Usage{usage}

	for _, item := range agent.snapshot() {
		provider := item.settlement().Provider

		// Without a provider nobody knows what the instance is.
		if provider == "" {
			continue
		}

		current := samples[item.id]

		item.mutex.Lock()

		// A container that starts again keeps its identity and loses its counters.
		current.Process += item.observed.Process

		item.mutex.Unlock()

		samples[item.id] = current
		measured := protocol.Usage{InstanceID: item.id, Source: provider, MemoryBytes: current.Memory}
		measured.CPUMillis, measured.ReceivedRate, measured.SentRate = current.since(meter.samples[item.id])

		if held, exists := meter.weights[item.id]; exists && held.taken.age(agent.clock) < 2*weighing {
			measured.DiskBytes = &held.bytes
		}

		usages = append(usages, measured)
	}

	meter.machine = machine
	meter.samples = samples
	meter.usages = usages
	meter.taken = mark(agent.clock)
}

// readings returns the latest measurements with their present age.
func (agent *Agent) readings() []protocol.Usage {
	meter := agent.meter

	meter.mutex.Lock()

	defer meter.mutex.Unlock()

	age := meter.taken.age(agent.clock)

	if len(meter.usages) == 0 || age > staleness {
		return nil
	}

	usages := slices.Clone(meter.usages)

	for index := range usages {
		usages[index].Age = max(age.Milliseconds(), 0)
	}

	return usages
}

// since returns the use of processors in thousandths and of the network in bytes per second between two samples. A value
// is nil when it was not counted both times by the same process.
func (current Sample) since(earlier Sample) (*int64, *int64, *int64) {
	span := current.Taken.Sub(earlier.Taken)

	if earlier.Taken.IsZero() || current.Process != earlier.Process || span <= 0 {
		return nil, nil, nil
	}

	var processor *int64

	if current.Processor != nil && earlier.Processor != nil && *current.Processor >= *earlier.Processor {
		used := int64(1000 * (*current.Processor - *earlier.Processor).Seconds() / span.Seconds())
		processor = &used
	}

	return processor, rate(current.Received, earlier.Received, span), rate(current.Sent, earlier.Sent, span)
}

func rate(current *int64, earlier *int64, span time.Duration) *int64 {
	if current == nil || earlier == nil || *current < *earlier {
		return nil
	}

	speed := int64(float64(*current-*earlier) / span.Seconds())

	return &speed
}

// measureMachine leaves out whatever the platform does not answer.
func measureMachine(ctx context.Context, directory string) (Sample, protocol.Usage) {
	scope, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	usage := protocol.Usage{Source: protocol.SourceMachine}
	sample := Sample{Taken: time.Now()}

	if times, err := cpu.TimesWithContext(scope, false); err == nil && len(times) == 1 {
		spent := times[0]
		seconds := spent.User + spent.System + spent.Nice + spent.Irq + spent.Softirq
		used := time.Duration(seconds * float64(time.Second))
		sample.Processor = &used
	}

	if memory, err := mem.VirtualMemoryWithContext(scope); err == nil && memory.Total >= memory.Available {
		usage.MemoryBytes = whole(memory.Total - memory.Available)
		usage.MemoryTotal = whole(memory.Total)
	}

	if volume, err := disk.UsageWithContext(scope, directory); err == nil && volume.Total > 0 {
		usage.DiskBytes = whole(volume.Used)
		usage.DiskTotal = whole(volume.Total)
	}

	if counters, err := net.IOCountersWithContext(scope, true); err == nil {
		sample.Received, sample.Sent = sumTraffic(counters)
	}

	return sample, usage
}

// sumTraffic counts physical interfaces only, so that a container's traffic is not counted twice.
func sumTraffic(counters []net.IOCountersStat) (*int64, *int64) {
	var received, sent uint64

	counted := false

	for _, item := range counters {
		if slices.ContainsFunc(virtual, func(prefix string) bool { return strings.HasPrefix(item.Name, prefix) }) ||
			strings.HasPrefix(item.Name, "Loopback") {
			continue
		}

		received += item.BytesRecv
		sent += item.BytesSent
		counted = true
	}

	if !counted {
		return nil, nil
	}

	return whole(received), whole(sent)
}

// sumFiles adds the sizes of files without following links. Files that vanish meanwhile are left out. It fails when there
// are more than limit entries.
func sumFiles(ctx context.Context, directory string, limit int) (int64, error) {
	var total int64

	entries := 0

	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		entries++

		if entries > limit {
			return errors.New("too many files to measure")
		}

		if err == nil {
			err = ctx.Err()
		}

		if err == nil && entry.Type().IsRegular() {
			var info fs.FileInfo

			if info, err = entry.Info(); err == nil {
				total += info.Size()
			}
		}

		if errors.Is(err, fs.ErrNotExist) && path != directory {
			return nil
		}

		return err
	})

	return total, err
}

func whole(value uint64) *int64 {
	converted := int64(min(value, 1<<62))

	return &converted
}
