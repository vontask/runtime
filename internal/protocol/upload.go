package protocol

// PathUploads accepts the offer of a file that a mandate wants in asset storage. The content follows as a transfer.
const PathUploads = "/agent/v1/uploads"

// PurposeAsset marks the transfers whose content becomes an asset.
const PurposeAsset = "asset"

// UploadState is what became of an offer.
type UploadState string

const (
	// UploadBegun means that a transfer exists, which the agent is offered like any other.
	UploadBegun UploadState = "begun"

	// UploadStored means that the workspace has the content already, so nothing needs to be sent.
	UploadStored UploadState = "stored"

	// UploadWaiting means that another instance is sending the same content, or that too many uploads are open.
	UploadWaiting UploadState = "waiting"
)

// UploadOffer names a wanted file exactly as the mandate does. An offer that the server did not ask for, or no longer
// wants, is refused with not_found.
type UploadOffer struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	WantedFile
}

// UploadAnswer says what the agent does next.
type UploadAnswer struct {
	State UploadState `json:"state"`

	// RetrySeconds is when to offer a waiting file again.
	RetrySeconds int `json:"retrySeconds,omitempty"`
}
