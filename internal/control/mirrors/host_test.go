package mirrors_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/settings"
)

// gitUser and gitToken open the repositories of a host over HTTPS.
const (
	gitUser  = "mirror-bot"
	gitToken = "ghp-token-SECRET-4f0d2c8a91"
)

// host is a real Git host on this machine. The programs of Git do the work behind an HTTPS and an SSH server.
type host struct {
	folder string

	web *httptest.Server

	shell string

	identity ssh.Signer

	mutex sync.Mutex

	// token is the only one that opens the repositories over HTTPS.
	token string

	// down makes every connection fail, and dropped loses the answer to the next push.
	down, dropped bool

	// authorised lists the public keys that may sign in.
	authorised []string

	// passwords lists every credential that arrived over HTTPS.
	passwords []string

	pushes int
}

func serveGit(t *testing.T) *host {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	_, private, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	host := &host{folder: t.TempDir(), token: gitToken}

	if host.identity, err = ssh.NewSignerFromKey(private); err != nil {
		t.Fatal(err)
	}

	host.web = httptest.NewTLSServer(http.HandlerFunc(host.serveWeb))
	host.web.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)

	t.Cleanup(host.web.Close)

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	host.shell = listener.Addr().String()

	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			connection, err := listener.Accept()

			if err != nil {
				return
			}

			go host.serveShell(connection)
		}
	}()

	return host
}

// trust lets a server under test reach the host.
func (host *host) trust(configured *settings.Settings) {
	configured.Networks = loopback
	configured.Roots = x509.NewCertPool()
	configured.Roots.AddCert(host.web.Certificate())
	configured.MirrorsPollInterval = testPollInterval
}

func (host *host) create(t *testing.T, name string) *repository {
	t.Helper()

	found := &repository{host: host, name: name + ".git", folder: filepath.Join(host.folder, name+".git")}

	run(t, "", "init", "--quiet", "--bare", "--initial-branch=main", found.folder)
	found.git(t, "config", "http.receivepack", "true")
	found.git(t, "config", "uploadpack.allowFilter", "true")

	return found
}

func (host *host) set(change func()) {
	host.mutex.Lock()

	defer host.mutex.Unlock()

	change()
}

func (host *host) count() int {
	host.mutex.Lock()

	defer host.mutex.Unlock()

	return host.pushes
}

func (host *host) received(password string) bool {
	host.mutex.Lock()

	defer host.mutex.Unlock()

	return slices.Contains(host.passwords, password)
}

func (host *host) serveWeb(w http.ResponseWriter, r *http.Request) {
	user, password, _ := r.BasicAuth()
	pushing := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack")

	host.mutex.Lock()
	host.passwords = append(host.passwords, password)
	down, dropped, token := host.down, host.dropped && pushing, host.token

	if pushing {
		host.pushes++
		host.dropped = false
	}

	host.mutex.Unlock()

	if down {
		panic(http.ErrAbortHandler)
	}

	if user != gitUser || password != token {
		// Hosts quote what they were sent, which must not reach a log or an answer of Runtime.
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		http.Error(w, "refused "+user+" with "+password, http.StatusUnauthorized)

		return
	}

	handler := &cgi.Handler{
		Path: gitProgram(), Args: []string{"http-backend"}, Dir: host.folder,
		Env: append(
			os.Environ(), "GIT_PROJECT_ROOT="+filepath.ToSlash(host.folder), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER="+user,
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*",
		),
		Stderr: io.Discard,
	}

	if dropped {
		handler.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	}

	handler.ServeHTTP(w, r)
}

func gitProgram() string {
	found, err := exec.LookPath("git")

	if err != nil {
		panic(err)
	}

	return found
}

func (host *host) serveShell(connection net.Conn) {
	defer connection.Close()

	host.mutex.Lock()

	down := host.down

	host.mutex.Unlock()

	if down {
		return
	}

	config := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			text := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))

			host.mutex.Lock()

			defer host.mutex.Unlock()

			for _, known := range host.authorised {
				if strings.HasPrefix(known, text) {
					return &ssh.Permissions{}, nil
				}
			}

			return nil, errors.New("unknown key")
		},
	}

	config.AddHostKey(host.identity)

	server, channels, requests, err := ssh.NewServerConn(connection, config)

	if err != nil {
		return
	}

	defer server.Close()

	go ssh.DiscardRequests(requests)

	for offered := range channels {
		channel, requests, err := offered.Accept()

		if err != nil {
			return
		}

		go host.serveChannel(channel, requests)
	}
}

func (host *host) serveChannel(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer channel.Close()

	for request := range requests {
		var command struct{ Text string }

		if request.Type != "exec" || ssh.Unmarshal(request.Payload, &command) != nil {
			_ = request.Reply(false, nil)

			continue
		}

		_ = request.Reply(true, nil)

		service, quoted, _ := strings.Cut(command.Text, " ")
		name := strings.Trim(strings.Trim(quoted, "'"), "/")
		program := exec.Command(
			gitProgram(), "-c", "safe.directory=*", strings.TrimPrefix(service, "git-"), filepath.Join(host.folder, name),
		)

		program.Stdout, program.Stderr = channel, channel.Stderr()

		input, err := program.StdinPipe()

		if err != nil {
			return
		}

		if service == "git-receive-pack" {
			host.set(func() { host.pushes++ })
		}

		if err := program.Start(); err != nil {
			return
		}

		go func() {
			_, _ = io.Copy(input, channel)
			_ = input.Close()
		}()

		status := struct{ Code uint32 }{}

		if program.Wait() != nil {
			status.Code = 1
		}

		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(status))

		return
	}
}

// hostKey is how a person would enter the key of the SSH server.
func (host *host) hostKey() string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(host.identity.PublicKey())))
}

// repository is a bare repository of a host.
type repository struct {
	host *host

	name string

	folder string
}

func (repository *repository) web() string {
	return repository.host.web.URL + "/" + repository.name
}

func (repository *repository) shell() string {
	return "ssh://git@" + repository.host.shell + "/" + repository.name
}

func (repository *repository) git(t *testing.T, arguments ...string) string {
	t.Helper()

	return run(t, repository.folder, arguments...)
}

// head is empty while the branch does not exist.
func (repository *repository) head(t *testing.T) string {
	t.Helper()

	return repository.git(t, "for-each-ref", "--format=%(objectname)", "refs/heads/main")
}

func (repository *repository) read(t *testing.T, path string) string {
	t.Helper()

	return repository.git(t, "show", "main:"+path)
}

// intrude adds a commit as somebody else would, with everything else unchanged.
func (repository *repository) intrude(t *testing.T, name string, content string) string {
	t.Helper()

	clone := t.TempDir()

	run(t, "", "clone", "--quiet", repository.folder, clone)

	if err := os.WriteFile(filepath.Join(clone, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	run(t, clone, "add", ".")
	run(t, clone, "-c", "user.name=Mallory", "-c", "user.email=mallory@example.com", "commit", "--quiet", "-m", "Edit")
	run(t, clone, "push", "--quiet", "origin", "HEAD:main")

	return repository.head(t)
}

// everything returns every object of the repository as text.
func (repository *repository) everything(t *testing.T) string {
	t.Helper()

	return repository.git(t, "log", "--all", "-p", "--format=fuller", "--root", "--text")
}

func run(t *testing.T, folder string, arguments ...string) string {
	t.Helper()

	command := exec.Command("git", append([]string{"-c", "core.autocrlf=false", "-c", "safe.directory=*"}, arguments...)...)
	command.Dir = folder

	output, err := command.CombinedOutput()

	if err != nil {
		t.Fatalf("git %v: %v\n%s", arguments, err, output)
	}

	return strings.TrimSpace(string(output))
}
