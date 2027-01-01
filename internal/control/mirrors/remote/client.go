package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/vontask/runtime/internal/control/delivery"
)

const (
	servicePull = "git-upload-pack"

	servicePush = "git-receive-pack"

	agentName = "vontask-runtime"

	// advertiseLimit bounds the list of branches that a host sends.
	advertiseLimit = 16 << 20

	// packLimit bounds what one download takes up, both as it is sent and after it was unpacked.
	packLimit = 1 << 30
)

// Options limits where a client connects.
type Options struct {
	// Networks lists private networks that the operator allows.
	Networks []netip.Prefix

	// Roots verifies HTTPS hosts instead of the system's certificates when it is set.
	Roots *x509.CertPool
}

// Client reaches repositories. It holds no credential and no state of any of them.
type Client struct {
	dialer *net.Dialer

	web *http.Client
}

func NewClient(options Options) *Client {
	web := delivery.NewClient(options.Networks, options.Roots)

	// The context of each call limits its time, because a large transfer may take minutes.
	web.Timeout = 0

	return &Client{dialer: delivery.NewDialer(options.Networks), web: web}
}

// Credential opens a repository. Username and Token belong to HTTPS, and Key to SSH.
type Credential struct {
	Username string `json:"username,omitempty"`

	Token string `json:"token,omitempty"`

	Key string `json:"key,omitempty"`
}

// Target is one branch, with everything that reaching it needs.
type Target struct {
	Address Address

	Branch string

	Credential Credential

	// Hosts lists the public keys with which an SSH host may identify itself.
	Hosts []string
}

func (target Target) reference() plumbing.ReferenceName {
	return plumbing.NewBranchReferenceName(target.Branch)
}

// link is one conversation with a service of the host.
type link interface {
	// advertise returns what the service says first.
	advertise() (io.Reader, error)

	// exchange sends the only request of the conversation and returns the answer.
	exchange(body []byte) (io.Reader, error)

	// judge explains an answer that ended early.
	judge(err error) error

	io.Closer
}

func (client *Client) open(ctx context.Context, target Target, service string) (link, *packp.AdvRefs, error) {
	var opened link
	var err error

	if target.Address.SSH() {
		opened, err = client.openShell(ctx, target, service)
	} else {
		opened = &webLink{ctx: ctx, client: client.web, target: target, service: service}
	}

	if err != nil {
		return nil, nil, err
	}

	content, err := opened.advertise()

	if err != nil {
		_ = opened.Close()

		return nil, nil, err
	}

	listing := packp.NewAdvRefs()

	// A repository without commits lists no branches, and some hosts send nothing but the end of the list.
	err = listing.Decode(content)

	if err != nil && !errors.Is(err, packp.ErrEmptyAdvRefs) {
		_ = opened.Close()

		return nil, nil, explain(ctx, opened.judge(err), CodeProtocol)
	}

	return opened, listing, nil
}

// ReadHead returns the commit at the end of the branch, or zero when the branch does not exist.
func (client *Client) ReadHead(ctx context.Context, target Target) (plumbing.Hash, error) {
	opened, listing, err := client.open(ctx, target, servicePull)

	if err != nil {
		return plumbing.ZeroHash, err
	}

	defer opened.Close()

	return listing.References[target.reference().String()], nil
}

// CheckWriting asks whether the host would take commits with this credential, and sends none.
func (client *Client) CheckWriting(ctx context.Context, target Target) error {
	opened, _, err := client.open(ctx, target, servicePush)

	if err != nil {
		return err
	}

	return opened.Close()
}

// Selection says how much of a commit to download.
type Selection struct {
	// Commit is the one to read, or zero for the end of the branch.
	Commit plumbing.Hash

	// Depth is how many commits to follow.
	Depth int

	// Filter leaves out objects where the host supports it. Otherwise they are downloaded too.
	Filter packp.Filter
}

// FetchObjects downloads a commit and returns its hash with the objects. Zero means that the branch does not exist.
func (client *Client) FetchObjects(
	ctx context.Context,
	target Target,
	selection Selection,
) (plumbing.Hash, storer.EncodedObjectStorer, error) {
	opened, listing, err := client.open(ctx, target, servicePull)

	if err != nil {
		return plumbing.ZeroHash, nil, err
	}

	defer opened.Close()

	head := listing.References[target.reference().String()]
	wanted := selection.Commit

	if wanted.IsZero() {
		wanted = head
	}

	if wanted.IsZero() {
		return plumbing.ZeroHash, nil, nil
	}

	offered := listing.Capabilities
	request := packp.NewUploadPackRequest()

	// Many hosts serve only the ends of branches. The history then has to be searched for the commit.
	direct := wanted == head || offered.Supports(capability.AllowReachableSHA1InWant) ||
		offered.Supports("allow-any-sha1-in-want")

	if !direct && head.IsZero() {
		return plumbing.ZeroHash, nil, fail(CodeCommit)
	}

	if err := announce(request.Capabilities, offered); err != nil {
		return plumbing.ZeroHash, nil, err
	}

	if offered.Supports(capability.OFSDelta) {
		_ = request.Capabilities.Set(capability.OFSDelta)
	}

	request.Wants = []plumbing.Hash{head}

	if direct {
		request.Wants[0] = wanted

		if selection.Depth > 0 && offered.Supports(capability.Shallow) {
			_ = request.Capabilities.Set(capability.Shallow)
			request.Depth = packp.DepthCommits(selection.Depth)
		}
	}

	if selection.Filter != "" && offered.Supports(capability.Filter) {
		_ = request.Capabilities.Set(capability.Filter)
		request.Filter = selection.Filter
	}

	objects, err := download(opened, request)

	if err != nil {
		return plumbing.ZeroHash, nil, explain(ctx, opened.judge(err), CodeProtocol)
	}

	if objects.HasEncodedObject(wanted) != nil {
		return plumbing.ZeroHash, nil, fail(CodeCommit)
	}

	return wanted, objects, nil
}

// announce names this program and refuses a repository whose hashes it cannot calculate.
func announce(chosen *capability.List, offered *capability.List) error {
	for _, format := range offered.Get(capability.ObjectFormat) {
		if format != "sha1" {
			return fail(CodeProtocol)
		}
	}

	if offered.Supports(capability.Agent) {
		_ = chosen.Set(capability.Agent, agentName)
	}

	return nil
}

func download(opened link, request *packp.UploadPackRequest) (*memory.Storage, error) {
	var body bytes.Buffer

	if err := request.UploadRequest.Encode(&body); err != nil {
		return nil, err
	}

	if err := pktline.NewEncoder(&body).Encodef("done\n"); err != nil {
		return nil, err
	}

	answer, err := opened.exchange(body.Bytes())

	if err != nil {
		return nil, err
	}

	response := packp.NewUploadPackResponse(request)

	if err := response.Decode(io.NopCloser(bufio.NewReader(answer))); err != nil {
		return nil, err
	}

	pack, err := io.ReadAll(io.LimitReader(response, packLimit+1))

	if err != nil {
		return nil, err
	}

	if len(pack) > packLimit {
		return nil, fail(CodeSize)
	}

	if err := weigh(pack); err != nil {
		return nil, err
	}

	objects := memory.NewStorage()

	return objects, packfile.UpdateObjectStorage(objects, bytes.NewReader(pack))
}

// weigh refuses a download that would take up far more memory than it has bytes. The scanner enforces the size that an
// object declares, and a delta declares the size of its result.
func weigh(pack []byte) error {
	scanner := packfile.NewScanner(bytes.NewReader(pack))
	_, count, err := scanner.Header()

	if err != nil {
		return err
	}

	total := uint64(0)

	for range count {
		header, err := scanner.NextObjectHeader()

		if err != nil {
			return err
		}

		total += uint64(header.Length)

		if total > packLimit {
			return fail(CodeSize)
		}

		if !header.Type.IsDelta() {
			continue
		}

		var delta bytes.Buffer

		if _, _, err := scanner.NextObject(&delta); err != nil {
			return err
		}

		_, rest := readSize(delta.Bytes())
		result, _ := readSize(rest)
		total += min(result, packLimit)

		if total > packLimit {
			return fail(CodeSize)
		}
	}

	return nil
}

func readSize(content []byte) (uint64, []byte) {
	var size uint64

	for index, part := range content {
		if index > 8 {
			break
		}

		size |= uint64(part&0x7f) << (7 * index)

		if part&0x80 == 0 {
			return size, content[index+1:]
		}
	}

	return packLimit, nil
}

// PushCommits moves the branch from one commit to another. The host refuses it when the branch is not where it is expected
// to be. There is no way to ask for anything else.
func (client *Client) PushCommits(
	ctx context.Context,
	target Target,
	former plumbing.Hash,
	latest plumbing.Hash,
	pack []byte,
) error {
	opened, listing, err := client.open(ctx, target, servicePush)

	if err != nil {
		return err
	}

	defer opened.Close()

	if listing.References[target.reference().String()] != former {
		return fail(CodePush)
	}

	request := packp.NewReferenceUpdateRequest()

	if err := announce(request.Capabilities, listing.Capabilities); err != nil {
		return err
	}

	// Without a report nobody could tell whether the host took the commits.
	if !listing.Capabilities.Supports(capability.ReportStatus) {
		return fail(CodeProtocol)
	}

	_ = request.Capabilities.Set(capability.ReportStatus)
	request.Commands = []*packp.Command{{Name: target.reference(), Old: former, New: latest}}

	var body bytes.Buffer

	if err := request.Encode(&body); err != nil {
		return fail(CodeProtocol)
	}

	body.Write(pack)

	answer, err := opened.exchange(body.Bytes())

	if err != nil {
		return explain(ctx, err, CodeUnreachable)
	}

	report := packp.NewReportStatus()

	if err := report.Decode(answer); err != nil {
		return explain(ctx, opened.judge(err), CodeProtocol)
	}

	if report.Error() != nil || len(report.CommandStatuses) != 1 {
		return fail(CodePush)
	}

	return nil
}
