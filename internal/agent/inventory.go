package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	// largest bounds a file whose digest is calculated, and reading bounds all of them in one search.
	largest = 256 << 20

	reading = 2 << 30

	// heaviest bounds the encoded inventory, below what the control plane accepts for one request.
	heaviest = 3 << 20

	// overhead is more than an encoded file needs besides its path and content.
	overhead = 256

	// shown is how many folders are listed, by their files and by their size.
	shown = 20

	// racy is how recently a file may have changed for its signature to miss a later change.
	racy = 2 * time.Second

	// distinct is the length from which a secret value in a path is not a coincidence.
	distinct = 8

	chunk = 256 << 10
)

// errLimited ends a search whose result is full.
var errLimited = errors.New("the inventory is full")

// findings is the state of one search.
type findings struct {
	scene *scene

	search *files.Search

	inventory protocol.Inventory

	// earlier and hashes are the digests of large files before and after.
	earlier map[string]hashed

	hashes map[string]hashed

	adoptable map[string]signature

	folders map[string]*protocol.Folder

	began time.Time

	// size estimates the encoded inventory, and read counts what was read for digests.
	size int

	read int64

	// curtailed is true once text was left out for lack of space.
	curtailed bool
}

// search lists the files that no release owns. It fails with errEngaged when the instance changes meanwhile.
func (scene *scene) search(ctx context.Context, earlier map[string]hashed) (*findings, error) {
	tree, err := files.Open(scene.location, files.Options{})

	if err != nil {
		return nil, err
	}

	defer tree.Close()

	result := &findings{
		scene: scene, earlier: earlier, hashes: map[string]hashed{}, adoptable: map[string]signature{},
		folders: map[string]*protocol.Folder{}, began: time.Now(),
		inventory: protocol.Inventory{
			InstanceID: scene.item.id, Placement: scene.placement, ReleaseID: scene.release, Request: scene.request,
			Candidates: []protocol.Candidate{},
		},
		search: &files.Search{
			Bounds: searchBounds, Yield: scene.yield,
			Enter: func(folder string) bool { return scene.rules.Reaches(folder, false) },
		},
	}

	limit, err := tree.Walk(ctx, result.search, func(found files.Found) error { return result.visit(ctx, found) })

	if errors.Is(err, errLimited) {
		limit = discovery.LimitFiles
		err = nil
	}

	if err != nil {
		return nil, err
	}

	// What was owned when the search began may not be owned any more.
	if err := scene.yield(); err != nil {
		return nil, err
	}

	result.inventory.Complete = limit == ""
	result.inventory.Limit = limit

	if limit == "" && result.curtailed {
		result.inventory.Limit = discovery.LimitContent
	}

	result.inventory.Folders = result.rank()

	return result, nil
}

func (result *findings) visit(ctx context.Context, found files.Found) error {
	scene := result.scene
	verdict := scene.rules.Decide(found.Path)

	// A rule for the files of a world says enough about the folder that stands for all of them.
	if found.World && !verdict.Listed {
		verdict = scene.rules.Decide(found.Path + "/" + discovery.WorldFile)
	}

	if !verdict.Listed || (!found.World && scene.owned[fold(found.Path)]) || scene.tells(found.Path) {
		return nil
	}

	if len(result.inventory.Candidates) == discovery.RowLimit {
		return errLimited
	}

	candidate := protocol.Candidate{
		Path: found.Path, Size: found.Info.Size(), Modified: found.Info.ModTime().UTC(),
	}

	if found.World {
		candidate.Size = 0
		candidate.Withheld = string(discovery.World)
	} else if err := result.examine(ctx, found, verdict, &candidate); err != nil {
		return err
	}

	cost := overhead + len(strconv.Quote(candidate.Path))
	content := len(candidate.Content) * 4 / 3

	for _, finding := range candidate.Findings {
		cost += overhead + 2*len(finding.Reference) + 2*len(strings.Join(finding.Key, "\",\""))
	}

	if result.size+cost > heaviest {
		return errLimited
	}

	// The file is listed all the same, so nothing is lost but the text.
	if result.size+cost+content > heaviest {
		candidate.Content = nil
		content = 0
		result.curtailed = true
	}

	if verdict.Adopt && !found.World {
		result.adoptable[found.Path] = sign(found.Info)
	}

	result.size += cost + content
	result.inventory.Candidates = append(result.inventory.Candidates, candidate)

	result.count(candidate)

	return nil
}

// tells reports whether a name itself contains a secret value of the release.
func (scene *scene) tells(name string) bool {
	return scene.telling.Replace(name) != name
}

// examine reads what the rules allow. A file that cannot be read is listed with what its folder says about it.
func (result *findings) examine(
	ctx context.Context,
	found files.Found,
	verdict discovery.Verdict,
	candidate *protocol.Candidate,
) error {
	scene := result.scene

	// These files change all the time, or their digest would confirm a guess of what they hold.
	reason := discovery.JudgeName(found.Path)

	if _, protected := scene.detector.Name(found.Path); protected && reason == "" {
		reason = discovery.Credentials
	}

	if reason != "" {
		candidate.Withheld = string(reason)

		return nil
	}

	signature := sign(found.Info)

	if known, exists := result.earlier[found.Path]; exists && known.signature == signature {
		result.hashes[found.Path] = known
		candidate.Digest = known.Digest
		candidate.Withheld = string(known.Reason)

		return nil
	}

	file, info, err := found.Open()

	if err != nil {
		candidate.Withheld = string(discovery.Off)

		return nil
	}

	defer file.Close()

	head, err := io.ReadAll(io.LimitReader(file, discovery.ContentLimit+1))

	if err != nil {
		candidate.Withheld = string(discovery.Off)

		return nil
	}

	if len(head) <= discovery.ContentLimit {
		result.settle(head, info, verdict, candidate)

		return nil
	}

	reason = discovery.JudgeHead(head)

	if reason == "" {
		reason = discovery.TooLarge
	}

	// The beginning says enough about most files. Without a digest, nothing about the credential can be guessed.
	if reason == discovery.TooLarge && scene.protects(found.Path, head) {
		reason = discovery.Credentials
	}

	candidate.Size = info.Size()
	candidate.Withheld = string(reason)

	excessive := info.Size() > largest || result.read+info.Size() > reading

	if reason == discovery.Credentials || reason == discovery.Database || excessive {
		return nil
	}

	digest, err := result.hash(ctx, file, head)

	if err != nil {
		return err
	}

	after, err := file.Stat()

	// The digest of a file that is being written describes nothing that ever existed.
	if err != nil || digest == "" || sign(after) != sign(info) {
		return nil
	}

	candidate.Digest = digest

	if signature = sign(info); result.began.Sub(signature.Modified) > racy {
		result.hashes[found.Path] = hashed{signature: signature, Digest: digest, Reason: reason}
	}

	return nil
}

// settle decides about a file that was read completely. Only text without credentials leaves the machine.
func (result *findings) settle(
	content []byte,
	info fs.FileInfo,
	verdict discovery.Verdict,
	candidate *protocol.Candidate,
) {
	scene := result.scene
	reason := discovery.Judge(candidate.Path, content)
	report := sensitive.Report{}

	// A binary file can hold a key as well, although nothing in it can be masked.
	if reason == "" || reason == discovery.Binary {
		report = scene.detector.Inspect(candidate.Path, content)
	}

	masked, findings, separate := report.Mask(content)
	betrayed := scene.betrays(string(content))

	if len(findings) == 0 {
		masked = content
	}

	switch {
	case !separate:
		reason = discovery.Credentials
	case betrayed && (len(findings) == 0 || scene.exposes(masked, findings)):
		// The value stands where detection expects none, so nobody can say what else belongs to it.
		reason = discovery.Credentials
		findings = nil
	}

	candidate.Size = int64(len(content))
	candidate.Modified = info.ModTime().UTC()

	if len(findings) > 0 || reason == discovery.Credentials {
		candidate.Digest = signContent(scene.secret, content)
	} else if !scene.concealed {
		// Without the secret values, nobody can tell whether the digest is that of one.
		candidate.Digest = release.HashContent(content)
	}

	if reason == "" && (!verdict.Content || scene.concealed) {
		reason = discovery.Off
	}

	candidate.Withheld = string(reason)

	if reason == "" {
		candidate.Content = masked
	}

	if !scene.concealed {
		candidate.Findings = findings
	}
}

// protects reports whether the whole lines at the beginning of a file hold a credential.
func (scene *scene) protects(name string, head []byte) bool {
	if end := bytes.LastIndexByte(head, '\n'); end >= 0 {
		head = head[:end]
	}

	return scene.betrays(string(head)) || len(scene.detector.Inspect(name, head).Findings) > 0
}

// betrays reports whether the text contains a secret value of the release.
func (scene *scene) betrays(text string) bool {
	return scene.masks.Replace(text) != text
}

// exposes reports whether something about to be sent contains a secret value of the release.
func (scene *scene) exposes(content []byte, findings []protocol.Finding) bool {
	return scene.betrays(string(content)) || slices.ContainsFunc(findings, func(finding protocol.Finding) bool {
		return scene.tells(strings.Join(finding.Key, "\n")) || scene.tells(finding.Reference)
	})
}

// hash continues after the part that was already read. It returns nothing for a file that cannot be read to its end.
func (result *findings) hash(ctx context.Context, file *os.File, head []byte) (string, error) {
	hash := sha256.New()
	buffer := make([]byte, chunk)
	source := io.MultiReader(bytes.NewReader(head), file)

	for {
		if err := result.search.Rest(ctx); err != nil {
			return "", err
		}

		count, err := source.Read(buffer)
		result.read += int64(count)

		// The file may grow without end while it is read.
		if result.read > reading {
			return "", nil
		}

		_, _ = hash.Write(buffer[:count])

		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(hash.Sum(nil)), nil
		}

		if err != nil {
			return "", nil //nolint:nilerr // The file is listed without a digest.
		}
	}
}

// count adds a file to the first two folders of its path, which is where a pattern can be corrected.
func (result *findings) count(candidate protocol.Candidate) {
	segments := strings.Split(candidate.Path, "/")
	name := strings.Join(segments[:min(len(segments)-1, 2)], "/")
	folder := result.folders[name]

	if folder == nil {
		folder = &protocol.Folder{Path: name}
		result.folders[name] = folder
	}

	folder.Files++
	folder.Bytes += candidate.Size
}

// rank returns the folders with the most files together with those that take the most space.
func (result *findings) rank() []protocol.Folder {
	folders := make([]protocol.Folder, 0, len(result.folders))

	for _, folder := range result.folders {
		folders = append(folders, *folder)
	}

	bySize := func(first, second protocol.Folder) int {
		return cmp.Or(
			cmp.Compare(second.Bytes, first.Bytes), cmp.Compare(second.Files, first.Files),
			strings.Compare(first.Path, second.Path),
		)
	}

	if len(folders) <= shown {
		slices.SortFunc(folders, bySize)

		return folders
	}

	slices.SortFunc(folders, func(first, second protocol.Folder) int {
		return cmp.Or(cmp.Compare(second.Files, first.Files), strings.Compare(first.Path, second.Path))
	})

	chosen := slices.Clone(folders[:shown/2])

	slices.SortFunc(folders, bySize)

	for _, folder := range folders {
		if len(chosen) == shown {
			break
		}

		if !slices.Contains(chosen, folder) {
			chosen = append(chosen, folder)
		}
	}

	slices.SortFunc(chosen, bySize)

	return chosen
}
