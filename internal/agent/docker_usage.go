package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// measuring limits the containers read at once.
const measuring = 8

// Measure reads the counters of every running container of the agent. One that stops meanwhile has no sample.
func (docker *Docker) Measure(ctx context.Context) (map[string]Sample, error) {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance).Add("status", "running"))

	if err != nil {
		return nil, err
	}

	var group sync.WaitGroup
	var mutex sync.Mutex
	var failure error

	slots := make(chan struct{}, measuring)
	samples := make(map[string]Sample, len(items))

	for _, item := range items {
		if docker.foreign(item.Labels) {
			continue
		}

		slots <- struct{}{}

		group.Go(func() {
			defer func() { <-slots }()

			sample, err := docker.count(ctx, item.ID)

			mutex.Lock()

			defer mutex.Unlock()

			switch {
			case err == nil:
				samples[item.Labels[labelInstance]] = sample
			case !errdefs.IsNotFound(err):
				failure = err
			}
		})
	}

	group.Wait()

	return samples, failure
}

func (docker *Docker) count(ctx context.Context, id string) (Sample, error) {
	result, err := docker.engine.ContainerStats(ctx, id, client.ContainerStatsOptions{})

	if err != nil {
		return Sample{}, fmt.Errorf("read container statistics: %w", err)
	}

	defer result.Body.Close()

	var stats container.StatsResponse

	if err := json.NewDecoder(result.Body).Decode(&stats); err != nil {
		return Sample{}, fmt.Errorf("decode container statistics: %w", err)
	}

	return convertStats(id, stats), nil
}

// convertStats leaves out what the engine did not count. A container that stopped meanwhile has no counters at all.
func convertStats(id string, stats container.StatsResponse) Sample {
	sample := Sample{Process: id, Taken: stats.Read}

	// Windows counts in units of 100 nanoseconds and reports only the private working set.
	unit := time.Nanosecond
	memory := stats.MemoryStats.Usage

	if stats.OSType == "windows" {
		unit = 100 * time.Nanosecond
		memory = stats.MemoryStats.PrivateWorkingSet
	}

	if used := stats.CPUStats.CPUUsage.TotalUsage; used > 0 {
		processor := time.Duration(used) * unit
		sample.Processor = &processor
	}

	if memory > 0 {
		// The kernel takes these pages back when it needs them. The name depends on the version of cgroups.
		cached, exists := stats.MemoryStats.Stats["inactive_file"]

		if !exists {
			cached = stats.MemoryStats.Stats["total_inactive_file"]
		}

		sample.Memory = whole(memory - min(cached, memory))
	}

	if len(stats.Networks) > 0 {
		var received, sent uint64

		for _, network := range stats.Networks {
			received += network.RxBytes
			sent += network.TxBytes
		}

		sample.Received = whole(received)
		sample.Sent = whole(sent)
	}

	return sample
}
