package recovery

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"

	"filippo.io/age"
)

// Contents is what a backup holds besides the database and the bytes of its assets. It is stored only encrypted.
type Contents struct {
	// Variables are the settings of the server, including addresses that contain a password.
	Variables map[string]string `json:"variables"`

	// Masters holds the master keys in the form of their file.
	Masters []string `json:"masters"`

	Files []File `json:"files"`

	Assets []Asset `json:"assets"`
}

// File is a file that the settings name.
type File struct {
	Path string `json:"path"`

	Content []byte `json:"content"`
}

// Asset connects an object of the normal asset storage with the one that holds its encrypted bytes.
type Asset struct {
	Profile string `json:"profile"`

	Key string `json:"key"`

	Size int64 `json:"size"`

	// Digest is the SHA-256 digest of the original bytes.
	Digest string `json:"digest"`

	// Object is the key of the encrypted bytes in the backup.
	Object string `json:"object"`
}

// ErrIdentity reports that none of the recovery keys opens the backup.
var ErrIdentity = errors.New("this recovery key does not open the backup")

// ParseRecipients reads public keys and refuses a set that cannot be used together.
func ParseRecipients(texts []string) ([]age.Recipient, error) {
	if len(texts) == 0 {
		return nil, errors.New("at least one public recovery key is required")
	}

	//nolint:staticcheck // It accepts classical keys as well, which Generate makes.
	recipients, err := age.ParseRecipients(strings.NewReader(strings.Join(texts, "\n")))

	// The text is not quoted, because it may be a private key that was put in the wrong place.
	if err != nil || len(recipients) != len(texts) {
		return nil, errors.New("a public recovery key starts with age1, as printed by runtime-server recovery keygen")
	}

	if _, err := age.Encrypt(io.Discard, recipients...); err != nil {
		return nil, errors.New("post-quantum and other public recovery keys cannot be combined")
	}

	return recipients, nil
}

// ParseIdentities reads the private recovery keys of a file.
func ParseIdentities(source io.Reader) ([]age.Identity, error) {
	identities, err := age.ParseIdentities(source)

	if err != nil {
		return nil, errors.New("the file holds no private recovery key, which starts with AGE-SECRET-KEY-")
	}

	return identities, nil
}

// Generate returns a new recovery key and its public part.
func Generate() (string, string, error) {
	//nolint:staticcheck // A post-quantum key has 2,000 characters, which nobody can copy from paper.
	identity, err := age.GenerateX25519Identity()

	if err != nil {
		return "", "", fmt.Errorf("generate recovery key: %w", err)
	}

	return identity.String(), identity.Recipient().String(), nil
}

// Seal returns what produce writes, compressed and encrypted. Nothing is kept on disk. The caller closes the reader,
// which also ends produce when the encrypted bytes are no longer wanted.
func Seal(recipients []age.Recipient, produce func(io.Writer) error) io.ReadCloser {
	reader, writer := io.Pipe()

	go func() {
		writer.CloseWithError(seal(writer, recipients, produce))
	}()

	return reader
}

func seal(target io.Writer, recipients []age.Recipient, produce func(io.Writer) error) error {
	encrypted, err := age.Encrypt(target, recipients...)

	if err != nil {
		return fmt.Errorf("encrypt: %w", err)
	}

	compressed := gzip.NewWriter(encrypted)

	if err := produce(compressed); err != nil {
		return err
	}

	if err := compressed.Close(); err != nil {
		return err
	}

	return encrypted.Close()
}

// Unseal reverses Seal.
func Unseal(source io.Reader, identities []age.Identity) (io.Reader, error) {
	opened, err := Decrypt(source, identities)

	if err != nil {
		return nil, err
	}

	expanded, err := gzip.NewReader(opened)

	if err != nil {
		return nil, fmt.Errorf("expand: %w", err)
	}

	return expanded, nil
}

// Encrypt returns the encrypted form of content that is too compact to compress.
func Encrypt(source io.Reader, recipients []age.Recipient) (io.Reader, error) {
	encrypted, err := age.EncryptReader(source, recipients...)

	if err != nil {
		return nil, fmt.Errorf("encrypt: %w", err)
	}

	return encrypted, nil
}

// Decrypt reverses Encrypt.
func Decrypt(source io.Reader, identities []age.Identity) (io.Reader, error) {
	opened, err := age.Decrypt(source, identities...)

	var unmatched *age.NoIdentityMatchError

	if errors.As(err, &unmatched) {
		return nil, ErrIdentity
	}

	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}

	return opened, nil
}

// SealContents returns the encrypted form of contents.
func SealContents(contents Contents, recipients []age.Recipient) ([]byte, error) {
	var sealed bytes.Buffer

	err := seal(&sealed, recipients, func(target io.Writer) error {
		return json.NewEncoder(target).Encode(contents)
	})

	return sealed.Bytes(), err
}

// OpenContents reverses SealContents.
func OpenContents(source io.Reader, identities []age.Identity) (Contents, error) {
	var contents Contents

	opened, err := Unseal(source, identities)

	if err != nil {
		return Contents{}, err
	}

	if err := json.NewDecoder(opened).Decode(&contents); err != nil {
		return Contents{}, fmt.Errorf("read the contents of the backup: %w", err)
	}

	return contents, nil
}

// Meter counts and hashes what passes through it.
type Meter struct {
	source io.Reader

	hash hash.Hash

	size int64
}

func NewMeter(source io.Reader) *Meter {
	return &Meter{source: source, hash: sha256.New()}
}

func (meter *Meter) Read(buffer []byte) (int, error) {
	count, err := meter.source.Read(buffer)

	meter.hash.Write(buffer[:count])
	meter.size += int64(count)

	return count, err
}

// Size returns how many bytes were read.
func (meter *Meter) Size() int64 {
	return meter.size
}

// Digest returns the SHA-256 digest of what was read, in hexadecimal.
func (meter *Meter) Digest() string {
	return hex.EncodeToString(meter.hash.Sum(nil))
}
