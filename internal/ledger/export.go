package ledger

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"strconv"
	"time"
)

const (
	format = "vontask-audit-export"

	lineLimit = 64 << 20

	noticeComplete = "This file proves that no record from its first to its last sequence is missing or altered."

	noticeFiltered = "This file holds selected records. It proves that Runtime exported it and that it has not " +
		"changed since. It does not prove that nothing was left out."
)

const (
	typeHeader     = "header"
	typePruned     = "pruned"
	typeRecord     = "record"
	typeCheckpoint = "checkpoint"
	typeTrailer    = "trailer"
)

// Header is the first line of an export.
type Header struct {
	Type string `json:"type"`

	Format string `json:"format"`

	Version int `json:"version"`

	Chain string `json:"chain"`

	// ID is the audit record of the export.
	ID string `json:"exportId"`

	At time.Time `json:"at"`

	// Complete means that the file holds every record after After, up to and including Through.
	Complete bool `json:"complete"`

	Notice string `json:"notice"`

	Filters map[string]any `json:"filters,omitempty"`

	After int64 `json:"after"`

	Through int64 `json:"through"`

	// Previous is the hash at After. Only a complete file has it.
	Previous *Hash `json:"previousHash,omitempty"`

	KeyID string `json:"keyId"`
}

type line struct {
	Type string `json:"type"`

	Sequence int64 `json:"sequence"`

	Hash *Hash `json:"hash"`

	Record json.RawMessage `json:"record"`

	Checkpoint *Checkpoint `json:"checkpoint"`
}

type statement struct {
	Type string `json:"type"`

	Checkpoint Checkpoint `json:"checkpoint"`
}

// Writer produces an export. Close it only when every record was written, because the trailer marks the file finished.
type Writer struct {
	output io.Writer

	signer *Signer

	header Header

	digest hash.Hash

	records int64
}

// NewWriter writes the header. The pruned checkpoint is needed when a complete file starts where pruning ended.
func NewWriter(output io.Writer, signer *Signer, header Header, pruned *Checkpoint) (*Writer, error) {
	header.Type = typeHeader
	header.Format = format
	header.Version = Version
	header.KeyID = signer.key.ID
	header.Notice = noticeFiltered

	if header.Complete {
		header.Notice = noticeComplete
	}

	writer := &Writer{output: output, signer: signer, header: header, digest: sha256.New()}

	if err := writer.write(header); err != nil {
		return nil, err
	}

	if pruned == nil {
		return writer, nil
	}

	return writer, writer.write(statement{Type: typePruned, Checkpoint: *pruned})
}

// Append writes one encoded record. The hash is left out of a filtered file, where nothing could check it.
func (writer *Writer) Append(stored Link, record []byte) error {
	// The encoder of the standard library would escape characters inside the record and so change what was hashed.
	content := append([]byte(nil), `{"type":"record","sequence":`...)

	content = strconv.AppendInt(content, stored.Sequence, 10)

	if writer.header.Complete {
		content = append(content, `,"hash":"`+stored.Hash.String()+`"`...)
	}

	content = append(content, `,"record":`...)
	content = append(content, record...)
	content = append(content, '}')

	writer.records++

	return writer.send(content)
}

// Close writes the checkpoint of a complete file and the signed trailer. It leaves the output open.
func (writer *Writer) Close(head *Checkpoint) error {
	if head != nil {
		if err := writer.write(statement{Type: typeCheckpoint, Checkpoint: *head}); err != nil {
			return err
		}
	}

	link := Link{Sequence: writer.records, Hash: Hash(writer.digest.Sum(nil))}

	return writer.write(statement{
		Type:       typeTrailer,
		Checkpoint: writer.signer.Sign(PurposeExport, writer.header.Chain, link, time.Now()),
	})
}

func (writer *Writer) write(value any) error {
	content, err := json.Marshal(value)

	if err != nil {
		return fmt.Errorf("encode export line: %w", err)
	}

	return writer.send(content)
}

func (writer *Writer) send(content []byte) error {
	content = append(content, '\n')

	writer.digest.Write(content)

	if _, err := writer.output.Write(content); err != nil {
		return fmt.Errorf("write export: %w", err)
	}

	return nil
}

// Report is what an export proves.
type Report struct {
	Valid bool `json:"valid"`

	Chain string `json:"chain"`

	// Complete means that the file proves its range has no gaps. A valid file without it may omit matching records.
	Complete bool `json:"complete"`

	Records int64 `json:"records"`

	After int64 `json:"after"`

	Through int64 `json:"through"`

	Previous *Hash `json:"previousHash,omitempty"`

	// Pruned is present when the records before the file were removed by retention.
	Pruned *Checkpoint `json:"pruned,omitempty"`

	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`

	Problem *Problem `json:"problem,omitempty"`
}

// Verify reads an unmodified export and reports the first problem. Known is a checkpoint kept elsewhere, or nil. The
// error reports input that could not be read or is not an export.
func Verify(input io.Reader, key Key, known *Checkpoint) (Report, error) {
	scanner := bufio.NewScanner(input)

	scanner.Buffer(nil, lineLimit)
	scanner.Split(split)

	var header Header

	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &header) != nil || header.Format != format {
		return Report{}, errors.Join(errors.New("the input is not a Runtime audit export"), scanner.Err())
	}

	if header.Version != Version {
		return Report{}, fmt.Errorf("export version %d is not supported", header.Version)
	}

	check := &inspection{
		key:    key,
		known:  known,
		digest: sha256.New(),
		report: Report{
			Chain: header.Chain, Complete: header.Complete, After: header.After, Through: header.Through,
			Previous: header.Previous,
		},
	}

	check.digest.Write(scanner.Bytes())

	problem := check.open(header)

	for problem == nil && scanner.Scan() {
		problem = check.read(scanner.Bytes())
	}

	if err := scanner.Err(); err != nil {
		return Report{}, fmt.Errorf("read export: %w", err)
	}

	if problem == nil && !check.closed {
		problem = &Problem{
			Code: CodePartial, Sequence: check.link.Sequence,
			Message: "The file ends after this sequence without a trailer.",
		}
	}

	if problem == nil && known != nil && !check.matched {
		problem = &Problem{
			Code: CodeDiverged, Sequence: known.Sequence, Message: "The file does not reach your checkpoint.",
		}
	}

	check.report.Problem = problem
	check.report.Valid = problem == nil

	return check.report, nil
}

type inspection struct {
	key Key

	known *Checkpoint

	digest hash.Hash

	report Report

	link Link

	closed bool

	matched bool
}

func (check *inspection) open(header Header) *Problem {
	if header.KeyID != check.key.ID {
		return &Problem{Code: CodeKey, Message: "The file was signed with a different key than the one you supplied."}
	}

	check.link.Sequence = header.After

	if !header.Complete {
		return nil
	}

	if header.Previous == nil || (header.After == 0 && *header.Previous != Hash{}) {
		return &Problem{Code: CodeAltered, Message: "The file does not start from a valid hash."}
	}

	check.link.Hash = *header.Previous

	return check.compare()
}

func (check *inspection) read(content []byte) *Problem {
	var item line

	last := check.link.Sequence

	if check.closed || json.Unmarshal(content, &item) != nil {
		return check.altered(last, "The file has a line that Runtime did not write.")
	}

	if item.Type == typeTrailer {
		return check.finish(item.Checkpoint)
	}

	check.digest.Write(content)

	switch item.Type {
	case typeRecord:
		return check.follow(item)
	case typePruned, typeCheckpoint:
	default:
		return check.altered(last, "The file has a line that Runtime did not write.")
	}

	purpose := PurposeHead

	if item.Type == typePruned {
		purpose = PurposePrune
	}

	if item.Checkpoint == nil || !check.key.Accepts(*item.Checkpoint, purpose, check.report.Chain) {
		return &Problem{Code: CodeSignature, Sequence: last, Message: "A checkpoint has no valid signature."}
	}

	if item.Checkpoint.Link() != check.link {
		return &Problem{Code: CodeDiverged, Sequence: last, Message: "The records do not match the checkpoint."}
	}

	if item.Type == typePruned {
		check.report.Pruned = item.Checkpoint
	} else {
		check.report.Checkpoint = item.Checkpoint
	}

	return nil
}

func (check *inspection) follow(item line) *Problem {
	check.report.Records++

	if !check.report.Complete {
		if item.Sequence <= check.link.Sequence {
			return check.altered(item.Sequence, "The records are out of order.")
		}

		check.link.Sequence = item.Sequence

		return nil
	}

	if item.Hash == nil {
		return check.altered(item.Sequence, "The record has no hash.")
	}

	next, problem := check.link.Follow(Link{Sequence: item.Sequence, Hash: *item.Hash}, item.Record)

	if problem != nil {
		return problem
	}

	check.link = next

	return check.compare()
}

func (check *inspection) compare() *Problem {
	if check.known == nil || check.known.Sequence != check.link.Sequence {
		return nil
	}

	check.matched = check.known.Hash == check.link.Hash

	if check.matched {
		return nil
	}

	return &Problem{
		Code: CodeDiverged, Sequence: check.link.Sequence, Message: "The chain differs from your checkpoint.",
	}
}

func (check *inspection) finish(trailer *Checkpoint) *Problem {
	last := check.link.Sequence

	if trailer == nil || !check.key.Accepts(*trailer, PurposeExport, check.report.Chain) {
		return &Problem{Code: CodeSignature, Sequence: last, Message: "The trailer has no valid signature."}
	}

	if trailer.Sequence != check.report.Records || !bytes.Equal(trailer.Hash[:], check.digest.Sum(nil)) {
		return check.altered(last, "The file changed after Runtime exported it.")
	}

	// An empty chain has no checkpoint to sign.
	if check.report.Complete && check.report.Checkpoint == nil && last > 0 {
		return &Problem{Code: CodeSignature, Sequence: last, Message: "The file has no checkpoint for its last record."}
	}

	check.closed = true

	return nil
}

func (check *inspection) altered(sequence int64, message string) *Problem {
	return &Problem{Code: CodeFile, Sequence: sequence, Message: message}
}

// split keeps line endings because the trailer covers them.
func split(content []byte, final bool) (int, []byte, error) {
	if index := bytes.IndexByte(content, '\n'); index >= 0 {
		return index + 1, content[:index+1], nil
	}

	if final && len(content) > 0 {
		return len(content), content, nil
	}

	return 0, nil, nil
}
