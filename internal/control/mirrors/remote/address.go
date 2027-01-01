// Package remote speaks the Git protocol with one branch of one repository. It runs inside the process, connects only to
// permitted addresses, and reduces everything that a host answers to a code.
package remote

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	schemeHTTPS = "https"
	schemeSSH   = "ssh"

	sshPort = 22

	addressLimit = 2048
)

// ErrAddress reports an address of a form that is not supported.
var ErrAddress = errors.New("the address must be an https or ssh URL, or have the form user@host:path")

var (
	userPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

	hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

	shortPattern = regexp.MustCompile(`^([^@:/]+)@([^@:/\[\]]+):(.+)$`)
)

// Address locates a repository. Text is how a person wrote it.
type Address struct {
	Text string

	Scheme string

	User string

	Host string

	Port int

	Path string
}

// ParseAddress accepts an HTTPS URL, an SSH URL, and the short form of SSH. It reads no other form, so a local path or a
// helper program can never be meant.
func ParseAddress(text string) (Address, error) {
	if text == "" || len(text) > addressLimit || strings.ContainsFunc(text, forbidden) {
		return Address{}, ErrAddress
	}

	if !strings.Contains(text, "://") {
		return parseShort(text)
	}

	parsed, err := url.Parse(text)

	if err != nil || parsed.Opaque != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return Address{}, ErrAddress
	}

	address := Address{Text: text, Scheme: parsed.Scheme, Host: parsed.Hostname(), Path: parsed.Path}

	if port := parsed.Port(); port != "" {
		address.Port, err = strconv.Atoi(port)

		if err != nil || address.Port < 1 || address.Port > 65535 {
			return Address{}, ErrAddress
		}
	}

	if strings.Trim(address.Path, "/") == "" {
		return Address{}, ErrAddress
	}

	switch address.Scheme {
	case schemeHTTPS:
		if parsed.User != nil {
			return Address{}, ErrAddress
		}
	case schemeSSH:
		if parsed.User == nil {
			return Address{}, ErrAddress
		}

		if _, secret := parsed.User.Password(); secret {
			return Address{}, ErrAddress
		}

		address.User = parsed.User.Username()

		if address.Port == 0 {
			address.Port = sshPort
		}
	default:
		return Address{}, ErrAddress
	}

	return address, address.check()
}

func forbidden(letter rune) bool {
	return unicode.IsControl(letter) || unicode.IsSpace(letter)
}

func parseShort(text string) (Address, error) {
	parts := shortPattern.FindStringSubmatch(text)

	// A path that begins with a hyphen could be taken for an option by the program on the host.
	if parts == nil || strings.HasPrefix(parts[3], "-") || strings.Trim(parts[3], "/") == "" {
		return Address{}, ErrAddress
	}

	address := Address{
		Text: text, Scheme: schemeSSH, User: parts[1], Host: parts[2], Port: sshPort, Path: parts[3],
	}

	return address, address.check()
}

func (address Address) check() error {
	if net.ParseIP(address.Host) == nil && !hostPattern.MatchString(address.Host) {
		return ErrAddress
	}

	if address.Scheme == schemeSSH && !userPattern.MatchString(address.User) {
		return ErrAddress
	}

	return nil
}

// SSH reports whether the repository is reached over SSH.
func (address Address) SSH() bool {
	return address.Scheme == schemeSSH
}

// Endpoint is the host and port of an SSH address.
func (address Address) Endpoint() string {
	return net.JoinHostPort(address.Host, strconv.Itoa(address.Port))
}
