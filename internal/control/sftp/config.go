// Package sftp serves live instance files over SSH using Runtime identities and the same permissions, ownership
// rules, and audit records as the browser file API.
package sftp

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Default limits for one gateway process. They bound work that a single SFTP client can cause before any file or
// agent session is involved.
const (
	DefaultMaxConnections = 64

	DefaultMaxPerUser = 8

	DefaultMaxHandshakes = 16

	DefaultMaxChannels = 8

	DefaultMaxOpenFiles = 32

	DefaultHandshakeTimeout = 20 * time.Second

	maxHostKeyBytes = 64 << 10
)

// Config configures the optional SFTP listener. An empty Listen disables SFTP.
type Config struct {
	// Listen is the TCP address of the SFTP listener, such as 127.0.0.1:2022. Empty disables SFTP.
	Listen string

	// HostKeyFile is an unencrypted OpenSSH private key. It is required when Listen is set.
	HostKeyFile string

	// Limits default to the Default values above when zero. Negative values are refused.
	MaxConnections   int
	MaxPerUser       int
	MaxHandshakes    int
	MaxChannels      int
	MaxOpenFiles     int
	HandshakeTimeout time.Duration
}

// Enabled reports whether the operator configured SFTP to listen.
func (config Config) Enabled() bool {
	return strings.TrimSpace(config.Listen) != ""
}

func (config Config) defaults() Config {
	if config.MaxConnections == 0 {
		config.MaxConnections = DefaultMaxConnections
	}

	if config.MaxPerUser == 0 {
		config.MaxPerUser = DefaultMaxPerUser
	}

	if config.MaxHandshakes == 0 {
		config.MaxHandshakes = DefaultMaxHandshakes
	}

	if config.MaxChannels == 0 {
		config.MaxChannels = DefaultMaxChannels
	}

	if config.MaxOpenFiles == 0 {
		config.MaxOpenFiles = DefaultMaxOpenFiles
	}

	if config.HandshakeTimeout == 0 {
		config.HandshakeTimeout = DefaultHandshakeTimeout
	}

	return config
}

func (config Config) validate() error {
	if !config.Enabled() {
		return nil
	}

	if strings.TrimSpace(config.HostKeyFile) == "" {
		return errors.New("RUNTIME_SFTP_HOST_KEY_FILE is required when RUNTIME_SFTP_LISTEN is set")
	}

	if err := validateListen(config.Listen); err != nil {
		return err
	}

	for name, value := range map[string]int{
		"max connections": config.MaxConnections,
		"max per user":    config.MaxPerUser,
		"max handshakes":  config.MaxHandshakes,
		"max channels":    config.MaxChannels,
		"max open files":  config.MaxOpenFiles,
	} {
		if value < 0 {
			return fmt.Errorf("SFTP %s must not be negative", name)
		}
	}

	if config.HandshakeTimeout < 0 {
		return errors.New("SFTP handshake timeout must not be negative")
	}

	return nil
}

func validateListen(address string) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(address))

	if err != nil || strings.TrimSpace(host) == "" && strings.HasPrefix(address, ":") && port == "" {
		return errors.New("RUNTIME_SFTP_LISTEN must be a TCP address such as 127.0.0.1:2022")
	}

	number, err := strconv.Atoi(port)

	if err != nil || number < 0 || number > 65535 {
		return errors.New("RUNTIME_SFTP_LISTEN must name a TCP port between 0 and 65535")
	}

	return nil
}

// LoadHostKey reads and validates the server's host key. Missing files, encrypted keys, weak RSA or ECDSA keys, DSA
// keys, and files readable by other users are refused.
func LoadHostKey(path string) (ssh.Signer, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("an SFTP host key file is required")
	}

	info, err := os.Lstat(path)

	if err != nil {
		return nil, fmt.Errorf("read SFTP host key file: %w", err)
	}

	if !info.Mode().IsRegular() {
		return nil, errors.New("the SFTP host key must be a regular file, not a link or device")
	}

	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("the SFTP host key file must be accessible only by its owner")
	}

	if info.Size() == 0 || info.Size() > maxHostKeyBytes {
		return nil, errors.New("the SFTP host key file is empty or too large")
	}

	content, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("read SFTP host key file: %w", err)
	}

	signer, err := ssh.ParsePrivateKey(content)

	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "passphrase") ||
			strings.Contains(strings.ToLower(err.Error()), "encrypted") {
			return nil, errors.New("the SFTP host key must be an unencrypted OpenSSH private key")
		}

		return nil, errors.New("the SFTP host key is not a valid OpenSSH private key")
	}

	if err := validateHostKey(signer.PublicKey()); err != nil {
		return nil, err
	}

	return signer, nil
}

func validateHostKey(public ssh.PublicKey) error {
	if _, certificate := public.(*ssh.Certificate); certificate {
		return errors.New("use the host's own public key, not a certificate")
	}

	cryptoKey, ok := public.(ssh.CryptoPublicKey)

	if !ok {
		return errors.New("the SFTP host key uses an unsupported algorithm")
	}

	switch key := cryptoKey.CryptoPublicKey().(type) {
	case ed25519.PublicKey:
	case *rsa.PublicKey:
		if key.N.BitLen() < 2048 {
			return errors.New("the SFTP RSA host key must have at least 2048 bits")
		}
	case *ecdsa.PublicKey:
		if key.Curve.Params().BitSize < 256 {
			return errors.New("the SFTP ECDSA host key must use P-256 or a stronger curve")
		}
	default:
		return errors.New("the SFTP host key must be Ed25519, ECDSA P-256 or stronger, or RSA with at least 2048 bits")
	}

	switch public.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoRSA, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
	default:
		return errors.New("the SFTP host key uses an unsupported algorithm")
	}

	return nil
}

// ValidateConfig checks an SFTP configuration without starting a listener.
func ValidateConfig(config Config) error {
	if err := config.validate(); err != nil {
		return err
	}

	if config.Enabled() {
		if _, err := LoadHostKey(config.HostKeyFile); err != nil {
			return err
		}
	}

	return nil
}
