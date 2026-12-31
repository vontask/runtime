package protocol

// PathAssets serves the assets of releases assigned to an agent, by digest.
const PathAssets = "/agent/v1/assets"

// Location says where an agent downloads one asset.
type Location struct {
	// Address is a short-lived storage address. It is a credential and accepts no other, so an agent must neither log it
	// nor send its own credential there. An empty address means the content path of the control plane.
	Address string `json:"address,omitempty"`
}

// AssetContent is the path that serves an asset when storage cannot be reached directly. It honours a Range header of
// the form "bytes=N-".
func AssetContent(digest string) string {
	return PathAssets + "/" + digest + "/content"
}
