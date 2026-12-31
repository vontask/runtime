package agent

import "github.com/vontask/runtime/internal/protocol"

// mandated returns an instance's current mandate, or nil without any.
//
// This file stands in for the policy bundles that the agent will hold. Nothing is searched until they replace it.
func (agent *Agent) mandated(instance string) *protocol.Mandate {
	if agent.settings.mandate == nil {
		return nil
	}

	return agent.settings.mandate(instance)
}
