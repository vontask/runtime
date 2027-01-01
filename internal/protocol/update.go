package protocol

import "github.com/vontask/runtime/internal/update"

// UpdateReport tells the control plane how the software of an agent stands. The messages of this exchange only ever
// gain optional members, because agents of every protocol version use it.
type UpdateReport struct {
	// Version is that of the running agent.
	Version string `json:"version"`

	// Status is what the updater of the agent published last. It is nil while no updater has done so.
	Status *update.Status `json:"status,omitempty"`

	// Silent means that the updater has published nothing for update.Silence. Only the agent can compare the clocks.
	Silent bool `json:"silent,omitempty"`
}

// UpdateOrder names the version that an agent has to ask its updater for.
type UpdateOrder struct {
	ID string `json:"id"`

	Version string `json:"version"`
}
