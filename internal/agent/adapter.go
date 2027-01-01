package agent

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// capture bounds the output kept from one hook before it is redacted.
	capture = 64 << 10

	// lingering is how long output may stay open after a program has exited.
	lingering = 2 * time.Second
)

// Console is implemented by a provider that declares the console capability.
type Console interface {
	// Send passes one line to the application's console. It returns once the provider has accepted the line, which does
	// not say that the application acted on it.
	Send(ctx context.Context, instance string, line string) error
}

// Destination is an address that HTTP hooks may reach although the agent refuses it by default.
type Destination struct {
	Prefix netip.Prefix

	// Port is zero for every port.
	Port uint16
}

var nickname = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

var (
	// sensitive lists networks that lead to the machine itself or to a cloud's metadata. The standard library recognises
	// loopback, link-local, multicast, and unspecified addresses.
	sensitive = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("255.255.255.255/32"),
		// Metadata services of AWS over IPv6, Alibaba Cloud, Oracle Cloud, and Azure.
		netip.MustParsePrefix("fd00:ec2::/32"),
		netip.MustParsePrefix("100.100.100.200/32"),
		netip.MustParsePrefix("192.0.0.192/32"),
		netip.MustParsePrefix("168.63.129.16/32"),
	}

	// translated carries an IPv4 address in its last four bytes, and tunnelled one after its prefix.
	translated = netip.MustParsePrefix("64:ff9b::/96")
	tunnelled  = netip.MustParsePrefix("2002::/16")
)

// ParseCommands reads pairs such as drain=/usr/local/bin/drain. Empty text allows no command.
func ParseCommands(text string) (map[string]string, error) {
	commands := make(map[string]string)

	if strings.TrimSpace(text) == "" {
		return commands, nil
	}

	for pair := range strings.SplitSeq(text, ",") {
		name, location, _ := strings.Cut(strings.TrimSpace(pair), "=")

		if _, exists := commands[name]; exists {
			return nil, fmt.Errorf("hook command %q is allowed twice", name)
		}

		commands[name] = location
	}

	return commands, checkCommands(commands)
}

func checkCommands(commands map[string]string) error {
	for name, location := range commands {
		if !nickname.MatchString(name) || !filepath.IsAbs(location) {
			return fmt.Errorf("hook command %q must have the form name=/absolute/path", name)
		}

		// The command interpreter would read arguments as code.
		if extension := strings.ToLower(filepath.Ext(location)); extension == ".bat" || extension == ".cmd" {
			return fmt.Errorf("hook command %q must be a program and not a batch file", name)
		}
	}

	return nil
}

// ParseDestinations reads addresses or ranges, such as 127.0.0.1:8080, [::1]:8080, or 10.0.0.0/8.
func ParseDestinations(text string) ([]Destination, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}

	var destinations []Destination

	for part := range strings.SplitSeq(text, ",") {
		part = strings.TrimSpace(part)

		if both, err := netip.ParseAddrPort(part); err == nil && both.Port() != 0 {
			destinations = append(destinations, Destination{Prefix: single(both.Addr()), Port: both.Port()})
		} else if address, err := netip.ParseAddr(part); err == nil {
			destinations = append(destinations, Destination{Prefix: single(address)})
		} else if prefix, err := netip.ParsePrefix(part); err == nil {
			destinations = append(destinations, Destination{Prefix: prefix.Masked()})
		} else {
			return nil, fmt.Errorf("hook destination %q must be an address, an address and port, or a range", part)
		}
	}

	return destinations, nil
}

func single(address netip.Addr) netip.Prefix {
	address = address.WithZone("").Unmap()

	return netip.PrefixFrom(address, address.BitLen())
}

// permit checks what can be known about a hook without running it.
func (agent *Agent) permit(provider Provider, hook release.Hook) error {
	switch hook.Kind {
	case release.HookCommand:
		if len(hook.Command) == 0 || agent.settings.Commands[hook.Command[0]] == "" {
			return fail(codeRefused, fmt.Errorf("%w: its command is not in the agent's own list", errRefused))
		}
	case release.HookHTTP:
		address, err := url.Parse(hook.URL)

		// The parser's error quotes the address, which may hold a secret.
		if err != nil || (address.Scheme != "http" && address.Scheme != "https") || address.Hostname() == "" {
			return fail(codeRefused, errors.New("its URL is not a valid HTTP address"))
		}

		if literal, err := netip.ParseAddr(address.Hostname()); err == nil {
			standard := map[string]string{"http": "80", "https": "443"}[address.Scheme]

			return agent.reach(literal, cmp.Or(address.Port(), standard))
		}
	case release.HookConsole:
		if _, able := provider.(Console); !able || !hasCapability(provider, protocol.CapabilityConsole) {
			return fail(codeRefused, fmt.Errorf("%w: console input", ErrUnsupported))
		}

		// A variable could otherwise add a second line, which would be a second command.
		if hook.Input == "" || strings.ContainsFunc(hook.Input, unicode.IsControl) {
			return fail(codeRefused, errors.New("its input is not one line"))
		}
	default:
		return fail(codeRefused, fmt.Errorf("unknown hook kind %q", hook.Kind))
	}

	return nil
}

// reach decides from the address a connection would really use.
func (agent *Agent) reach(address netip.Addr, port string) error {
	number, err := strconv.ParseUint(port, 10, 16)
	address = address.WithZone("").Unmap()

	if err != nil {
		return fail(codeRefused, errors.New("its URL has an invalid port"))
	}

	for _, allowed := range agent.settings.Destinations {
		if allowed.Prefix.Contains(address) && (allowed.Port == 0 || uint64(allowed.Port) == number) {
			return nil
		}
	}

	if guarded(address) || own(address) {
		return fail(codeRefused, fmt.Errorf("%w: its destination needs the agent's own permission", errRefused))
	}

	return nil
}

func guarded(address netip.Addr) bool {
	if !address.IsValid() || address.IsLoopback() || address.IsUnspecified() || address.IsMulticast() ||
		address.IsLinkLocalUnicast() {
		return true
	}

	bytes := address.As16()

	if translated.Contains(address) {
		return guarded(netip.AddrFrom4([4]byte(bytes[12:16])))
	}

	if tunnelled.Contains(address) {
		return guarded(netip.AddrFrom4([4]byte(bytes[2:6])))
	}

	return slices.ContainsFunc(sensitive, func(network netip.Prefix) bool { return network.Contains(address) })
}

// own reports whether the address is one of this machine's, which reaches the same services as loopback. A list that
// cannot be read counts as a match.
func own(address netip.Addr) bool {
	addresses, err := net.InterfaceAddrs()

	if err != nil {
		return true
	}

	return slices.ContainsFunc(addresses, func(item net.Addr) bool {
		network, valid := item.(*net.IPNet)

		if !valid {
			return false
		}

		found, valid := netip.AddrFromSlice(network.IP)

		return valid && found.Unmap() == address
	})
}

// request makes one HTTP request without a proxy or redirects. The destination is checked when it is dialled, so a
// name cannot resolve to one address for the check and another for the connection.
func (agent *Agent) request(ctx context.Context, hook release.Hook, output *tail) error {
	dialer := &net.Dialer{
		Control: func(_ string, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)

			if err != nil {
				return fail(codeRefused, errRefused)
			}

			return agent.reach(target.Addr(), strconv.Itoa(int(target.Port())))
		},
	}

	client := &http.Client{
		Transport: &http.Transport{
			DialContext:            dialer.DialContext,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: capture,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	method := cmp.Or(hook.Method, http.MethodGet)
	request, err := http.NewRequestWithContext(ctx, method, hook.URL, strings.NewReader(hook.Body))

	if err != nil {
		return errors.New("the request is not valid")
	}

	for name, value := range hook.Headers {
		if strings.EqualFold(name, "Host") {
			request.Host = value

			continue
		}

		request.Header.Set(name, value)
	}

	response, err := client.Do(request)

	if err != nil {
		var problem *trouble
		var failure *url.Error

		if errors.As(err, &problem) {
			return problem
		}

		// The outer error only repeats the address.
		if errors.As(err, &failure) {
			err = failure.Err
		}

		return fmt.Errorf("the request failed: %w", err)
	}

	defer response.Body.Close()

	// A body that ends early does not change what the status said.
	_, _ = io.Copy(output, io.LimitReader(response.Body, capture+1))

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("the server answered with status %d", response.StatusCode)
	}

	return nil
}

// identify says which instance a request concerns, because every instance of a release has the same hook.
func (usher *usher) identify(phase string, hook release.Hook) release.Hook {
	headers := maps.Clone(hook.Headers)

	// Header names are case-insensitive, so the release must not hold another spelling of these.
	maps.DeleteFunc(headers, func(name string, _ string) bool {
		return strings.HasPrefix(strings.ToLower(name), "runtime-")
	})

	if headers == nil {
		headers = make(map[string]string)
	}

	headers["Runtime-Hook-Phase"] = phase
	headers["Runtime-Instance-Id"] = usher.item.id
	headers["Runtime-Instance-Name"] = usher.item.settlement().Name
	headers["Runtime-Operation-Id"] = usher.deed.Operation

	hook.Headers = headers

	return hook
}

// command runs a program that the agent's configuration names. It gets no shell, no input, and none of the agent's own
// environment beyond what programs need to start.
func (usher *usher) command(ctx context.Context, phase string, hook release.Hook, output *tail) error {
	location := usher.agent.settings.Commands[hook.Command[0]]
	program := exec.CommandContext(ctx, location, hook.Command[1:]...)

	program.Dir = filepath.Dir(location)
	program.Env = usher.surroundings(phase)
	program.Stdout = output
	program.Stderr = output
	program.WaitDelay = lingering

	err := confine(program)

	if err == nil {
		return nil
	}

	var exit *exec.ExitError

	if errors.As(err, &exit) {
		return fmt.Errorf("the command ended with %w", exit)
	}

	return fmt.Errorf("the command could not be run: %w", err)
}

func (usher *usher) surroundings(phase string) []string {
	inherited := []string{"PATH", "HOME", "LANG", "TZ", "TMPDIR"}

	if runtime.GOOS == "windows" {
		inherited = []string{"PATH", "PATHEXT", "SystemRoot", "SystemDrive", "USERPROFILE", "TEMP", "TMP"}
	}

	values := []string{
		"RUNTIME_HOOK_PHASE=" + phase,
		"RUNTIME_INSTANCE_ID=" + usher.item.id,
		"RUNTIME_INSTANCE_NAME=" + usher.item.settlement().Name,
		"RUNTIME_OPERATION_ID=" + usher.deed.Operation,
	}

	for _, name := range inherited {
		if value, exists := os.LookupEnv(name); exists {
			values = append(values, name+"="+value)
		}
	}

	return values
}

// tail keeps the first part of a hook's output and drops the rest without blocking whoever writes it.
type tail struct {
	mutex   sync.Mutex
	content []byte
	dropped bool
}

// Write never fails, because a program must not break over its output.
func (tail *tail) Write(content []byte) (int, error) {
	tail.mutex.Lock()

	defer tail.mutex.Unlock()

	kept := content[:min(len(content), capture-len(tail.content))]
	tail.content = append(tail.content, kept...)
	tail.dropped = tail.dropped || len(kept) < len(content)

	return len(content), nil
}

// text returns the output without control characters and secrets.
func (tail *tail) text(masks []string) string {
	tail.mutex.Lock()

	defer tail.mutex.Unlock()

	text := clean(string(tail.content), masks)

	if !tail.dropped {
		return text
	}

	// The cut may have split a secret, which is then no longer recognisable. No form of one is longer than this.
	longest := 0

	for _, mask := range masks {
		longest = max(longest, 6*len(mask))
	}

	return text[:max(len(text)-longest, 0)]
}

// clean removes control characters first, so that they cannot hide a secret, and then every form of the masks.
func clean(text string, masks []string) string {
	text = strings.Map(func(letter rune) rune {
		if letter != '\n' && letter != '\t' && (unicode.IsControl(letter) || letter == unicode.ReplacementChar) {
			return -1
		}

		return letter
	}, text)

	return strings.TrimSpace(redactor(masks).Replace(text))
}

// redactor recognises a secret as it is and in the encodings that requests, logs, and error messages use.
func redactor(masks []string) *strings.Replacer {
	forms := encodings(masks)
	pairs := make([]string, 0, 2*len(forms))

	for _, form := range forms {
		pairs = append(pairs, form, "[redacted]")
	}

	return strings.NewReplacer(pairs...)
}

func encodings(masks []string) []string {
	// A shorter line of a longer secret is usually punctuation.
	const shortest = 4

	var forms []string

	for _, mask := range masks {
		pieces := []string{mask, strings.TrimSpace(mask)}

		for line := range strings.Lines(mask) {
			if line = strings.TrimSpace(line); len(line) >= shortest {
				pieces = append(pieces, line)
			}
		}

		for _, piece := range pieces {
			forms = append(forms, disguise(piece)...)
		}
	}

	forms = slices.DeleteFunc(forms, func(form string) bool { return form == "" })

	// The replacer prefers earlier entries, so a secret that contains another must come first.
	slices.SortFunc(forms, func(first, second string) int {
		return cmp.Or(cmp.Compare(len(second), len(first)), cmp.Compare(first, second))
	})

	return slices.Compact(forms)
}

// disguise returns a secret as it is and in every encoding that is recognised.
func disguise(secret string) []string {
	quoted, _ := json.Marshal(secret)
	content := []byte(secret)

	return []string{
		secret, string(quoted[1 : len(quoted)-1]), url.QueryEscape(secret), url.PathEscape(secret),
		base64.StdEncoding.EncodeToString(content), base64.RawStdEncoding.EncodeToString(content),
		base64.URLEncoding.EncodeToString(content), base64.RawURLEncoding.EncodeToString(content),
	}
}

func shorten(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	return strings.ToValidUTF8(text[:limit], "") + "…"
}
