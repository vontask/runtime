package protocol

// SourceMachine marks a measurement of the whole machine. Any other source is the name of a provider.
const SourceMachine = "machine"

// Usage is one measurement of a machine or an instance. A nil value was not measured, which differs from zero.
type Usage struct {
	// InstanceID is empty for the machine.
	InstanceID string `json:"instanceId,omitempty"`

	Source string `json:"source"`

	// Age is how many milliseconds ago it was measured. The agent's own clock could be wrong.
	Age int64 `json:"age"`

	CPUMillis *int64 `json:"cpuMillis,omitempty"`

	MemoryBytes *int64 `json:"memoryBytes,omitempty"`

	MemoryTotal *int64 `json:"memoryTotal,omitempty"`

	DiskBytes *int64 `json:"diskBytes,omitempty"`

	DiskTotal *int64 `json:"diskTotal,omitempty"`

	// ReceivedRate and SentRate are bytes per second.
	ReceivedRate *int64 `json:"receivedRate,omitempty"`

	SentRate *int64 `json:"sentRate,omitempty"`
}
