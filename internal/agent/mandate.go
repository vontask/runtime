package agent

import "github.com/vontask/runtime/internal/protocol"

// mandated returns the mandate of an instance in the policy that Demand took into use, or nil without any.
func (agent *Agent) mandated(instance string) *protocol.Mandate {
	if agent.settings.mandate != nil {
		return agent.settings.mandate(instance)
	}

	agent.supplies.mutex.Lock()

	defer agent.supplies.mutex.Unlock()

	mandate, exists := agent.supplies.mandates[instance]

	if !exists {
		return nil
	}

	return &mandate
}
