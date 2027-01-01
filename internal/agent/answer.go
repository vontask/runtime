package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	detection "github.com/vontask/runtime/internal/sensitive"
)

// dedicated is the largest file that is delivered as one credential.
const dedicated = 64 << 10

// errIneligible means that a request does not entitle the control plane to the value, at least not now.
var errIneligible = errors.New("the request does not match the policy or the file")

// reply is what became of one request for a credential.
type reply struct {
	settled bool

	// again is the elapsed time of the next attempt.
	again time.Duration
}

// oblige delivers the credentials that the policy bundle asks for. Nothing about them is stored: every attempt reads
// the file again.
func (agent *Agent) oblige(ctx context.Context) {
	replies := make(map[string]reply)

	for pause(ctx, agent.clock, peering) {
		held := agent.charter.current()

		if held == nil {
			continue
		}

		wanted := make(map[string]bool)

		for _, item := range agent.snapshot() {
			mandate := held.mandates[item.id]

			if mandate == nil {
				continue
			}

			for _, request := range mandate.Secrets {
				key := item.id + "\n" + request.Request
				wanted[key] = true

				if earlier := replies[key]; earlier.settled || agent.clock.Elapsed() < earlier.again {
					continue
				}

				if !agent.barrier.pass(ctx) {
					return
				}

				replies[key] = agent.yield(ctx, item, mandate, request)
			}
		}

		for key := range replies {
			if !wanted[key] {
				delete(replies, key)
			}
		}
	}
}

// yield answers one request. Neither the value nor anything derived from it may reach a log here.
func (agent *Agent) yield(ctx context.Context, item *instance, mandate *mandate, wanted protocol.WantedSecret) reply {
	if !item.attempt() {
		return reply{}
	}

	value, err := agent.disclose(item, mandate, wanted)

	item.free()

	later := reply{again: agent.clock.Elapsed() + hesitation}

	if err != nil {
		agent.logger.Warn("A credential was not delivered.", "instance", item.id, "path", wanted.Path, "error", err)

		return later
	}

	err = agent.client.Deliver(ctx, protocol.SecretDelivery{
		InstanceID: item.id, Placement: mandate.Placement, Request: wanted.Request, Value: value,
	})

	if err != nil {
		agent.logger.Warn("Delivering a credential failed.", "instance", item.id, "path", wanted.Path, "error", err)
	}

	if err != nil && isTransient(err) {
		agent.sever()

		return later
	}

	return reply{settled: true}
}

// disclose reads a credential, provided that policy or a person allows it now and the file is still the one that the
// control plane knows. The caller must hold busy.
func (agent *Agent) disclose(item *instance, mandate *mandate, wanted protocol.WantedSecret) ([]byte, error) {
	rule := mandate.rule(wanted.Path)

	if rule == nil || (!rule.Credentials && !wanted.Decided) || mandate.lapsed(agent.tenure.state()) > 0 {
		return nil, errIneligible
	}

	item.mutex.Lock()

	settled := item.settled
	sound := item.recovered && item.damage == "" && item.fence <= settled.Placement

	item.mutex.Unlock()

	if !sound || settled.Interrupted || settled.Fenced > 0 || settled.Placement != mandate.Placement {
		return nil, errIneligible
	}

	folder, _, _ := strings.Cut(wanted.Path, "/")

	if strings.EqualFold(folder, ".runtime") {
		return nil, errIneligible
	}

	engine, err := agent.open(item)

	if err != nil {
		return nil, err
	}

	defer engine.Close()

	content, err := readText(engine.Location(), wanted.Path)

	if err != nil {
		return nil, err
	}

	digest, err := agent.sealer.seal(release.HashContent(content))

	if err != nil {
		return nil, err
	}

	if digest != wanted.Digest {
		return nil, errIneligible
	}

	return selectValue(mandate.detector.Inspect(wanted.Path, content), content, wanted.Reference)
}

// selectValue returns the text of one finding as it stands in the file, or the whole of a dedicated file.
func selectValue(report detection.Report, content []byte, reference string) ([]byte, error) {
	if reference == "" {
		if !report.Whole || len(content) > dedicated || !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
			return nil, errIneligible
		}

		return content, nil
	}

	matches := slices.DeleteFunc(slices.Clone(report.Findings), func(finding detection.Finding) bool {
		return finding.Reference != reference
	})

	if len(matches) != 1 || matches[0].Start < 0 || matches[0].End > len(content) {
		return nil, errIneligible
	}

	return bytes.Clone(content[matches[0].Start:matches[0].End]), nil
}

// readText reads a live file of a size that may leave the machine.
func readText(directory string, name string) ([]byte, error) {
	root, err := os.OpenRoot(directory)

	if err != nil {
		return nil, err
	}

	defer root.Close()

	info, err := root.Lstat(name)

	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return nil, errIneligible
	}

	if err != nil {
		return nil, err
	}

	file, err := root.Open(name)

	if err != nil {
		return nil, err
	}

	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, heaviest+1))

	if err == nil && len(content) > heaviest {
		return nil, errIneligible
	}

	return content, err
}

// Deliver sends one credential to the vault of the control plane.
func (client *Client) Deliver(ctx context.Context, delivery protocol.SecretDelivery) error {
	_, err := client.exchange(ctx, patience, protocol.PathSecrets, delivery, nil)

	return err
}
