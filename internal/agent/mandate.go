package agent

import "github.com/vontask/runtime/internal/protocol"

// mandated returns the rules for discovery in an instance's current mandate, or nil without any.
//
// This file stands in for the policy bundles that the agent will hold. Nothing is searched until they replace it.
func (agent *Agent) mandated(instance string) *protocol.Discovery {
	if agent.settings.discovery == nil {
		return nil
	}

	return agent.settings.discovery(instance)
}
