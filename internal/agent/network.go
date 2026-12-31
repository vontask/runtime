package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

const (
	// labelOwner holds the ID of the agent that created an object, because several agents may share one engine.
	labelOwner = "com.vontask.runtime.agent"

	// subnet is the prefix length of one instance's network.
	subnet = 28

	// general is the longest prefix that counts as a default route. Some VPN clients replace the default with halves.
	general = 7

	// contests bounds how often another program may take an address range between looking and creating.
	contests = 32
)

// ErrNetworks reports that every address range for instance networks is in use.
var ErrNetworks = errors.New("no address range is free for another instance network")

// confined is a provider that gives every instance a network and can hold only as many as there are address ranges.
type confined interface {
	// Limit returns the most instances the owner could have, counting those that already have a network.
	Limit(ctx context.Context, owner string) (int, error)

	// Orphans lists instances whose network this owner created and that have no container.
	Orphans(ctx context.Context, owner string) ([]string, error)

	// Reclaim removes the owner's networks of an instance, unless the instance has a container after all.
	Reclaim(ctx context.Context, owner, instance string) error
}

// CheckNetworks accepts private IPv4 ranges that do not overlap and hold at least one instance network.
func CheckNetworks(ranges []netip.Prefix) error {
	if len(ranges) == 0 {
		return errors.New("at least one network range is required")
	}

	for index, candidate := range ranges {
		address := candidate.Addr()

		if !address.Is4() || !address.IsPrivate() || candidate != candidate.Masked() ||
			candidate.Bits() <= general || candidate.Bits() > subnet {
			return fmt.Errorf("the network range %s must be a private IPv4 range between /8 and /%d", candidate, subnet)
		}

		if slices.ContainsFunc(ranges[:index], candidate.Overlaps) {
			return fmt.Errorf("the network range %s overlaps another one", candidate)
		}
	}

	return nil
}

// vacant returns the first subnet that overlaps nothing in use, and how many there are.
func vacant(ranges, used []netip.Prefix) (netip.Prefix, int) {
	var first netip.Prefix

	count := 0

	for _, whole := range ranges {
		start := number(whole.Addr())
		taken := make([]bool, 1<<(subnet-whole.Bits()))

		for _, other := range used {
			if !other.Overlaps(whole) {
				continue
			}

			// A range wider than the whole one begins at or before it.
			low := max(number(other.Masked().Addr()), start) - start
			width := uint32(1) << (32 - max(other.Bits(), whole.Bits()))

			for index := low >> (32 - subnet); index <= (low+width-1)>>(32-subnet); index++ {
				taken[index] = true
			}
		}

		for index, busy := range taken {
			if busy {
				continue
			}

			if count == 0 {
				var address [4]byte

				binary.BigEndian.PutUint32(address[:], start+uint32(index)<<(32-subnet))

				first = netip.PrefixFrom(netip.AddrFrom4(address), subnet)
			}

			count++
		}
	}

	return first, count
}

func number(address netip.Addr) uint32 {
	content := address.As4()

	return binary.BigEndian.Uint32(content[:])
}

// connect returns the instance's own network, creating it when there is none. A network that exists keeps its range.
func (docker *Docker) connect(ctx context.Context, spec Spec) (string, error) {
	// Two instances must not choose the same range.
	docker.mutex.Lock()

	defer docker.mutex.Unlock()

	networks, err := docker.networks(ctx, labelInstance+"="+spec.Instance)

	if err != nil {
		return "", err
	}

	if len(networks) > 0 {
		return networks[0].ID, nil
	}

	used, _, err := docker.survey(ctx, spec.Owner)

	if err != nil {
		return "", err
	}

	labels := map[string]string{labelInstance: spec.Instance}

	if spec.Owner != "" {
		labels[labelOwner] = spec.Owner
	}

	for range contests {
		chosen, count := vacant(docker.ranges, used)

		if count == 0 {
			return "", fmt.Errorf("%w: every part of %s is in use by docker networks or this machine's routes",
				ErrNetworks, joinRanges(docker.ranges))
		}

		result, err := docker.engine.NetworkCreate(ctx, "runtime-"+spec.Instance, client.NetworkCreateOptions{
			Driver: "bridge",
			IPAM:   &network.IPAM{Config: []network.IPAMConfig{{Subnet: chosen}}},
			Labels: labels,
		})

		if err == nil {
			return result.ID, nil
		}

		// Another program took the range since the survey.
		if !strings.Contains(strings.ToLower(err.Error()), "overlap") {
			return "", fmt.Errorf("create network: %w", err)
		}

		used = append(used, chosen)
	}

	return "", errors.New("create network: other programs keep taking the address ranges")
}

// survey returns every address range that a new network must avoid, and how many networks the owner has.
func (docker *Docker) survey(ctx context.Context, owner string) ([]netip.Prefix, int, error) {
	used, err := docker.routes()

	if err != nil {
		return nil, 0, fmt.Errorf("read routes: %w", err)
	}

	used = slices.DeleteFunc(used, func(route netip.Prefix) bool { return route.Bits() <= general })
	networks, err := docker.networks(ctx, "")

	if err != nil {
		return nil, 0, err
	}

	owned := 0

	for _, item := range networks {
		if owner != "" && item.Labels[labelOwner] == owner {
			owned++
		}

		for _, config := range item.IPAM.Config {
			if config.Subnet.IsValid() {
				used = append(used, config.Subnet)
			}
		}
	}

	return used, owned, nil
}

// Limit returns the most instances the owner could have on this engine.
func (docker *Docker) Limit(ctx context.Context, owner string) (int, error) {
	used, owned, err := docker.survey(ctx, owner)

	if err != nil {
		return 0, err
	}

	_, count := vacant(docker.ranges, used)

	return owned + count, nil
}

// Orphans lists instances whose network this owner created and that have no container.
func (docker *Docker) Orphans(ctx context.Context, owner string) ([]string, error) {
	networks, err := docker.networks(ctx, labelOwner+"="+owner)

	if err != nil || len(networks) == 0 {
		return nil, err
	}

	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance))

	if err != nil {
		return nil, err
	}

	runs, err := docker.find(ctx, client.Filters{}.Add("label", labelSubject))

	if err != nil {
		return nil, err
	}

	occupied := make(map[string]bool, len(items)+len(runs))

	for _, item := range items {
		occupied[item.Labels[labelInstance]] = true
	}

	for _, item := range runs {
		occupied[item.Labels[labelSubject]] = true
	}

	var orphans []string

	for _, item := range networks {
		if instance := item.Labels[labelInstance]; instance != "" && !occupied[instance] {
			orphans = append(orphans, instance)
		}
	}

	return orphans, nil
}

// Reclaim removes the owner's networks of an instance that has no container.
func (docker *Docker) Reclaim(ctx context.Context, owner, instance string) error {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil || len(items) > 0 {
		return err
	}

	// The engine would remove the network of a procedure that has a container but has not started yet.
	runs, err := docker.find(ctx, client.Filters{}.Add("label", labelSubject+"="+instance))

	if err != nil || len(runs) > 0 {
		return err
	}

	networks, err := docker.networks(ctx, labelOwner+"="+owner)

	if err != nil {
		return err
	}

	networks = slices.DeleteFunc(networks, func(item network.Summary) bool {
		return item.Labels[labelInstance] != instance
	})

	return docker.discard(ctx, networks)
}

// disconnect removes every network of the instance once no container has its identity.
func (docker *Docker) disconnect(ctx context.Context, instance string) error {
	items, err := docker.find(ctx, client.Filters{}.Add("label", labelInstance+"="+instance))

	if err != nil || len(items) > 0 {
		return err
	}

	networks, err := docker.networks(ctx, labelInstance+"="+instance)

	if err != nil {
		return err
	}

	return docker.discard(ctx, networks)
}

// discard fails for a network that something is attached to, because the engine refuses to remove it.
func (docker *Docker) discard(ctx context.Context, networks []network.Summary) error {
	for _, item := range networks {
		_, err := docker.engine.NetworkRemove(ctx, item.ID, client.NetworkRemoveOptions{})

		if err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("remove network: %w", err)
		}
	}

	return nil
}

// networks lists those with a label, or all of them when it is empty.
func (docker *Docker) networks(ctx context.Context, label string) ([]network.Summary, error) {
	var options client.NetworkListOptions

	if label != "" {
		options.Filters = client.Filters{}.Add("label", label)
	}

	result, err := docker.engine.NetworkList(ctx, options)

	if err != nil {
		return nil, fmt.Errorf("list networks: %w", err)
	}

	slices.SortFunc(result.Items, func(first, second network.Summary) int {
		return strings.Compare(first.ID, second.ID)
	})

	return result.Items, nil
}

func joinRanges(ranges []netip.Prefix) string {
	texts := make([]string, len(ranges))

	for index, item := range ranges {
		texts[index] = item.String()
	}

	return strings.Join(texts, ", ")
}
