package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	handshakeTimeout = 20 * time.Second

	// complaintLimit is how much of the messages of a host is read to tell a missing repository from a refusal.
	complaintLimit = 8 << 10

	keyComment = "vontask-runtime-mirror"
)

var errSeen = errors.New("the host key was read")

// hostAlgorithms lists the kinds of host keys that a scan asks for, strongest first.
var hostAlgorithms = []string{
	ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512,
}

// shellLink runs one service of Git on an SSH host. Only the host runs a program.
type shellLink struct {
	client *ssh.Client

	session *ssh.Session

	input io.WriteCloser

	output io.Reader

	complaint *complaint

	release func() bool
}

// complaint keeps the beginning of what a host writes for people. It is only searched for known phrases.
type complaint struct {
	mutex sync.Mutex

	text bytes.Buffer
}

func (complaint *complaint) Write(content []byte) (int, error) {
	complaint.mutex.Lock()

	defer complaint.mutex.Unlock()

	room := max(complaintLimit-complaint.text.Len(), 0)

	complaint.text.Write(content[:min(room, len(content))])

	return len(content), nil
}

func (complaint *complaint) mentions(phrases ...string) bool {
	complaint.mutex.Lock()

	defer complaint.mutex.Unlock()

	text := strings.ToLower(complaint.text.String())

	return slices.ContainsFunc(phrases, func(phrase string) bool { return strings.Contains(text, phrase) })
}

func (client *Client) openShell(ctx context.Context, target Target, service string) (link, error) {
	signer, err := ssh.ParsePrivateKey([]byte(target.Credential.Key))

	if err != nil {
		return nil, fail(CodeCredential)
	}

	known, algorithms, err := readHosts(target.Hosts)

	if err != nil {
		return nil, fail(CodeHost)
	}

	recognised, refused := false, false

	config := &ssh.ClientConfig{
		User: target.Address.User,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			recognised = slices.ContainsFunc(known, func(stored ssh.PublicKey) bool {
				return bytes.Equal(stored.Marshal(), key.Marshal())
			})
			refused = !recognised

			if refused {
				return errors.New("unknown host key")
			}

			return nil
		},
		HostKeyAlgorithms: algorithms,
	}

	connection, err := client.shake(ctx, target.Address, config)

	switch {
	case refused:
		return nil, fail(CodeHost)
	case err != nil && recognised && strings.Contains(err.Error(), "unable to authenticate"):
		return nil, fail(CodeAccess)
	case err != nil && strings.Contains(err.Error(), "no common algorithm for host key"):
		return nil, fail(CodeHost)
	case err != nil:
		return nil, explain(ctx, err, CodeUnreachable)
	}

	opened := &shellLink{client: connection, complaint: &complaint{}}

	// Nothing in an SSH connection observes a context.
	opened.release = context.AfterFunc(ctx, func() { _ = connection.Close() })

	if err := opened.start(service, target.Address.Path); err != nil {
		_ = opened.Close()

		return nil, explain(ctx, err, CodeProtocol)
	}

	return opened, nil
}

// shake connects and signs in within a time limit. Its error may quote the host and must be reduced to a code.
func (client *Client) shake(ctx context.Context, address Address, config *ssh.ClientConfig) (*ssh.Client, error) {
	endpoint := address.Endpoint()
	connection, err := client.dialer.DialContext(ctx, "tcp", endpoint)

	if err != nil {
		return nil, err
	}

	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })

	defer stop()

	if err := connection.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		_ = connection.Close()

		return nil, err
	}

	secured, channels, requests, err := ssh.NewClientConn(connection, endpoint, config)

	if err != nil {
		_ = connection.Close()

		return nil, err
	}

	if err := connection.SetDeadline(time.Time{}); err != nil {
		_ = secured.Close()

		return nil, err
	}

	return ssh.NewClient(secured, channels, requests), nil
}

func (link *shellLink) start(service string, path string) error {
	session, err := link.client.NewSession()

	if err != nil {
		return err
	}

	link.session = session
	session.Stderr = link.complaint

	if link.input, err = session.StdinPipe(); err != nil {
		return err
	}

	if link.output, err = session.StdoutPipe(); err != nil {
		return err
	}

	return session.Start(service + " '" + strings.ReplaceAll(path, "'", `'\''`) + "'")
}

func (link *shellLink) advertise() (io.Reader, error) {
	return link.output, nil
}

func (link *shellLink) exchange(body []byte) (io.Reader, error) {
	// A host that refuses stops reading, and its answer says why.
	_, _ = link.input.Write(body)
	_ = link.input.Close()

	return link.output, nil
}

// judge tells from the messages of the host why it ended the conversation. They are never passed on.
func (link *shellLink) judge(err error) error {
	if Code(err) != "" {
		return err
	}

	// The program has ended or is about to. Waiting collects what it wrote last.
	_ = link.input.Close()

	finished := make(chan struct{})

	go func() {
		defer close(finished)

		_ = link.session.Wait()
	}()

	select {
	case <-finished:
	case <-time.After(time.Second):
	}

	switch {
	case link.complaint.mentions("permission denied", "access denied", "denied to", "read only", "read-only",
		"not authorized", "not authorised", "insufficient permission", "not allowed"):
		return fail(CodeAccess)
	case link.complaint.mentions("not found", "does not exist", "does not appear to be a git repository",
		"not a git repository", "no such"):
		return fail(CodeRepository)
	default:
		return err
	}
}

func (link *shellLink) Close() error {
	if link.release != nil {
		link.release()
	}

	return link.client.Close()
}

// readHosts returns the stored keys and the algorithms with which a host can prove that it has one of them.
func readHosts(texts []string) ([]ssh.PublicKey, []string, error) {
	var keys []ssh.PublicKey
	var algorithms []string

	for _, text := range texts {
		key, err := ParseHost(text)

		if err != nil {
			return nil, nil, err
		}

		keys = append(keys, key)

		if key.Type() == ssh.KeyAlgoRSA {
			algorithms = append(algorithms, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		} else {
			algorithms = append(algorithms, key.Type())
		}
	}

	if len(keys) == 0 {
		return nil, nil, errors.New("no host key is stored")
	}

	return keys, algorithms, nil
}

// ParseHost reads a public key that is written as its algorithm and its content.
func ParseHost(text string) (ssh.PublicKey, error) {
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(text))

	if err != nil || len(options) > 0 || len(bytes.TrimSpace(rest)) > 0 {
		return nil, errors.New("not a public key")
	}

	if _, certificate := key.(*ssh.Certificate); certificate {
		return nil, errors.New("a certificate is not a host key")
	}

	return key, nil
}

// ParsePublic reads the public half of a credential.
func ParsePublic(text string) (ssh.PublicKey, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(text))

	return key, err
}

// FormatKey writes a public key without a comment.
func FormatKey(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// ScanHosts asks an SSH host for its keys without signing in. Nobody has verified what it returns.
func (client *Client) ScanHosts(ctx context.Context, address Address) ([]ssh.PublicKey, error) {
	var keys []ssh.PublicKey
	var failure error

	for _, algorithm := range hostAlgorithms {
		var found ssh.PublicKey

		_, err := client.shake(ctx, address, &ssh.ClientConfig{
			User:              address.User,
			HostKeyAlgorithms: []string{algorithm},
			HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
				found = key

				return errSeen
			},
		})

		if found != nil {
			keys = append(keys, found)

			continue
		}

		failure = explain(ctx, err, CodeUnreachable)

		// A host without this kind of key may have another. One that cannot be reached at all is not asked again.
		if err != nil && !strings.Contains(err.Error(), "no common algorithm") {
			break
		}
	}

	if len(keys) == 0 {
		return nil, failure
	}

	return keys, nil
}

// KeyPair is an SSH key with the half that may be shown.
type KeyPair struct {
	Private string

	Public string

	Fingerprint string
}

// GenerateKey creates an Ed25519 key.
func GenerateKey() (KeyPair, error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		return KeyPair{}, fmt.Errorf("generate SSH key: %w", err)
	}

	block, err := ssh.MarshalPrivateKey(private, keyComment)

	if err != nil {
		return KeyPair{}, fmt.Errorf("encode SSH key: %w", err)
	}

	return DescribeKey(string(pem.EncodeToMemory(block)))
}

// DescribeKey reads a private key. Its error never quotes the key.
func DescribeKey(private string) (KeyPair, error) {
	signer, err := ssh.ParsePrivateKey([]byte(private))

	if err != nil {
		return KeyPair{}, errors.New("the private key cannot be read or is encrypted")
	}

	public := signer.PublicKey()

	return KeyPair{
		Private: private, Public: FormatKey(public) + " " + keyComment, Fingerprint: ssh.FingerprintSHA256(public),
	}, nil
}
