package agent

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

var testRanges = []netip.Prefix{netip.MustParsePrefix("10.251.128.0/20")}

func TestVacantAvoidsEveryRangeInUse(t *testing.T) {
	prefixes := func(texts ...string) (result []netip.Prefix) {
		for _, text := range texts {
			result = append(result, netip.MustParsePrefix(text))
		}

		return result
	}
	for name, test := range map[string]struct {
		ranges, used []netip.Prefix
		first        string
		count        int
	}{
		"empty":            {prefixes("10.0.0.0/24"), nil, "10.0.0.0/28", 16},
		"wider route":      {prefixes("10.0.0.0/24", "192.168.0.0/27"), prefixes("10.0.0.0/8"), "192.168.0.0/28", 2},
		"smaller networks": {prefixes("10.0.0.0/26"), prefixes("10.0.0.5/32", "10.0.0.16/30", "10.0.0.24/29"), "10.0.0.32/28", 2},
		"several subnets":  {prefixes("10.0.0.0/24"), prefixes("10.0.0.0/25", "10.0.0.128/26"), "10.0.0.192/28", 4},
		"host bits":        {prefixes("10.0.0.0/27"), prefixes("10.0.0.17/28"), "10.0.0.0/28", 1},
		"other family":     {prefixes("10.0.0.0/28"), prefixes("fd00::/8"), "10.0.0.0/28", 1},
		"the end":          {prefixes("10.255.255.0/24"), prefixes("10.255.255.0/25", "10.255.255.128/26", "10.255.255.192/27", "10.255.255.224/28"), "10.255.255.240/28", 1},
	} {
		if first, count := vacant(test.ranges, test.used); first.String() != test.first || count != test.count {
			t.Errorf("%s: %s, %d", name, first, count)
		}
	}
	if _, count := vacant(prefixes("10.0.0.0/27"), prefixes("10.0.0.0/27")); count != 0 {
		t.Errorf("a full range has %d free", count)
	}
}

func TestRoutesOfThisMachineAreFound(t *testing.T) {
	routes, err := readRoutes()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(routes, func(route netip.Prefix) bool {
		return route.Contains(netip.MustParseAddr("127.0.0.1")) && route.Bits() > 0
	}) {
		t.Errorf("routes = %v", routes)
	}
}

func TestInstancesOfAnotherAgentAreNotReported(t *testing.T) {
	r := newRig(t)
	r.engine.processes["theirs"] = &process{running: true, owner: "another"}
	r.engine.processes["ours"] = &process{running: true, owner: identity}
	r.engine.processes["unmarked"] = &process{running: true}
	r.start()
	report := r.latest(func(report protocol.Report) bool { return len(report.Instances) > 0 })
	var ids []string
	for _, item := range report.Instances {
		ids = append(ids, item.ID)
	}
	if !slices.Equal(ids, []string{"ours", "unmarked"}) {
		t.Errorf("reported %v", ids)
	}
}

// freeBlock returns the first /24 of a /22 that no network on the engine uses, because an interrupted run leaves its
// networks behind.
func freeBlock(t *testing.T) netip.Prefix {
	t.Helper()
	docker, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	if _, err := docker.Probe(t.Context()); err != nil {
		t.Skipf("no Docker engine: %v", err)
	}
	networks, err := docker.networks(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for third := 0; third < 128; third += 4 {
		whole := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 251, byte(third), 0}), 22)
		used := slices.ContainsFunc(networks, func(item network.Summary) bool {
			return slices.ContainsFunc(item.IPAM.Config, func(config network.IPAMConfig) bool {
				return config.Subnet.IsValid() && config.Subnet.Overlaps(whole)
			})
		})
		if !used {
			return netip.PrefixFrom(whole.Addr(), 24)
		}
	}
	t.Fatal("every test range is in use")

	return netip.Prefix{}
}

func TestDockerHoldsManyInstanceNetworks(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a Docker engine")
	}
	// The range holds 64 networks. Another network takes 16 of them, and a route one more.
	block := freeBlock(t)
	ranges := []netip.Prefix{netip.PrefixFrom(block.Addr(), 22)}
	base := block.Addr().As4()
	route := netip.PrefixFrom(netip.AddrFrom4([4]byte{base[0], base[1], base[2] + 1, 4}), 32)
	open := func() *Docker {
		t.Helper()
		docker, err := NewDocker(ranges, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = docker.Close() })
		docker.routes = func() ([]netip.Prefix, error) {
			routes, err := readRoutes()

			return append(routes, route, netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("0.0.0.0/1")), err
		}

		return docker
	}
	docker, rival := open(), open()
	ctx := t.Context()
	if _, err := docker.Probe(ctx); err != nil {
		t.Skipf("no Docker engine: %v", err)
	}
	prefix := fmt.Sprintf("test-%d-", time.Now().UnixNano())
	owner, other := prefix+"owner", prefix+"other"
	t.Cleanup(func() {
		for _, agent := range []string{owner, other} {
			networks, err := docker.networks(context.Background(), labelOwner+"="+agent)
			if err := errors.Join(err, docker.discard(context.Background(), networks)); err != nil {
				t.Error(err)
			}
		}
	})
	create := func(name, label string, subnet string) {
		t.Helper()
		_, err := docker.engine.NetworkCreate(ctx, prefix+name, client.NetworkCreateOptions{
			IPAM:   &network.IPAM{Config: []network.IPAMConfig{{Subnet: netip.MustParsePrefix(subnet)}}},
			Labels: map[string]string{labelOwner: label},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	create("foreign", other, block.String())
	if limit, err := docker.Limit(ctx, owner); err != nil || limit != 47 {
		t.Fatalf("limit = %d, %v", limit, err)
	}

	// Two agents on one engine compete for the same range.
	var group sync.WaitGroup
	failures := make([]error, 40)
	ids := make([]string, len(failures))
	spec := func(index int) (*Docker, Spec) {
		if index%2 == 0 {
			return docker, Spec{Instance: fmt.Sprint(prefix, index), Owner: owner}
		}

		return rival, Spec{Instance: fmt.Sprint(prefix, index), Owner: other}
	}
	for worker := range 4 {
		group.Go(func() {
			for index := worker; index < len(ids); index += 4 {
				provider, spec := spec(index)
				ids[index], failures[index] = provider.connect(ctx, spec)
			}
		})
	}
	group.Wait()
	if err := errors.Join(failures...); err != nil {
		t.Fatal(err)
	}
	var subnets []netip.Prefix
	networks, err := docker.networks(ctx, labelInstance)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range networks {
		if !slices.Contains(ids, item.ID) {
			continue
		}
		subnet := item.IPAM.Config[0].Subnet
		if subnet.Bits() != 28 || !ranges[0].Overlaps(subnet) || subnet.Overlaps(route) || slices.ContainsFunc(subnets, subnet.Overlaps) {
			t.Errorf("subnet = %s", subnet)
		}
		subnets = append(subnets, subnet)
	}
	if len(subnets) != 40 {
		t.Fatalf("networks = %d", len(subnets))
	}

	// A restarted agent finds its networks, even when its range has changed.
	restarted := open()
	restarted.ranges = testRanges
	for index, id := range ids {
		_, spec := spec(index)
		if found, err := restarted.connect(ctx, spec); err != nil || found != id {
			t.Fatalf("instance %d has network %s, want %s: %v", index, found, id, err)
		}
	}

	// A container works in one of the last networks, and is replaced when somebody has removed its network.
	_, err = docker.engine.ImageInspect(ctx, testImage)
	if errdefs.IsNotFound(err) {
		defer func() { _, _ = docker.engine.ImageRemove(ctx, testImage, client.ImageRemoveOptions{}) }()
	}
	_, last := spec(38)
	last.Directory = t.TempDir()
	last.Workload = release.Workload{Image: testImage, Mount: "/data", Command: []string{"sleep", "600"}, StopSeconds: 1}
	t.Cleanup(func() {
		if err := docker.Remove(context.Background(), last.Instance); err != nil {
			t.Error(err)
		}
	})
	if err := errors.Join(docker.Prepare(ctx, last), docker.Ensure(ctx, last), docker.Start(ctx, last.Instance), docker.Stop(ctx, last.Instance)); err != nil {
		t.Fatal(err)
	}
	if err := docker.disconnect(ctx, last.Instance); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(docker.Ensure(ctx, last), docker.Start(ctx, last.Instance)); err != nil {
		t.Fatalf("starting without the old network: %v", err)
	}
	if observation, err := docker.Observe(ctx, last.Instance); err != nil || !observation.running() || observation.Owner != owner {
		t.Fatalf("observation = %+v, %v", observation, err)
	}

	for index := 40; index < 47; index++ {
		provider, spec := spec(index)
		if _, err := provider.connect(ctx, spec); err != nil {
			t.Fatalf("network %d: %v", index, err)
		}
	}
	full := last
	full.Instance = prefix + "full"
	if err := docker.Prepare(ctx, full); !errors.Is(err, ErrNetworks) {
		t.Fatalf("a full range: %v", err)
	}
	if limit, err := docker.Limit(ctx, owner); err != nil || limit != 24 {
		t.Fatalf("limit of a full range = %d, %v", limit, err)
	}

	// Of its 24 networks the agent keeps the one with a container and the one with a record, and no other agent's go.
	agent, err := New(Settings{Address: "http://127.0.0.1:1", Directory: t.TempDir(), Providers: []Provider{docker}, Substitute: resolve.Substitute})
	if err != nil {
		t.Fatal(err)
	}
	agent.id = owner
	_, kept := spec(0)
	if err := os.MkdirAll(filepath.Join(agent.settings.Directory, "instances", kept.Instance), 0o700); err != nil {
		t.Fatal(err)
	}
	busy := agent.obtain(fmt.Sprint(prefix, 2))
	agent.reclaim(ctx)
	mine, err := docker.networks(ctx, labelOwner+"="+owner)
	theirs, failure := docker.networks(ctx, labelOwner+"="+other)
	if err != nil || failure != nil || len(mine) != 3 || len(theirs) != 24 || len(agent.snapshot()) != 1 {
		t.Fatalf("own = %d, others = %d, known = %d, %v, %v", len(mine), len(theirs), len(agent.snapshot()), err, failure)
	}
	for _, item := range mine {
		if !slices.Contains([]string{last.Instance, kept.Instance, busy.id}, item.Labels[labelInstance]) {
			t.Errorf("kept %s", item.Labels[labelInstance])
		}
	}
	if err := docker.Prepare(ctx, full); err != nil {
		t.Errorf("a freed range is not used again: %v", err)
	}
}
