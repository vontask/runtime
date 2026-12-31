//go:build panel

// Package panel starts disposable Pterodactyl and Pelican installations and runs the agent's panel tests beside them.
package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	// image reads its command from STARTUP as the images made for panels do.
	image = "vontask-panel-app:test"

	dockerfile = `FROM busybox:1.37.0
WORKDIR /home/container
ENTRYPOINT ["/bin/sh", "-c", "eval \"exec $(echo \"$STARTUP\" | sed -e 's/{{/${/g' -e 's/}}/}/g')\""]
`

	first = "25570"
)

// product is what differs between the two installations. The pinned versions are the ones the documentation names.
type product struct {
	name   string
	panel  string
	wings  string
	subnet string
	// environment configures the panel's container.
	environment []string
	// database says whether the panel needs MariaDB and Redis.
	database bool
	// command precedes the arguments of Wings, because only one of the images has an entry point.
	command []string
	// setup prints one line of JSON with the keys and the IDs of the owner and the egg.
	setup string
	node  []string
}

var products = []product{
	{
		name: "pterodactyl", panel: "ghcr.io/pterodactyl/panel:v2.0.0", wings: "ghcr.io/pterodactyl/wings:v1.13.6", subnet: "10.251.250",
		database: true,
		environment: []string{
			"APP_URL=http://panel", "APP_ENVIRONMENT_ONLY=true", "DB_HOST=database", "DB_DATABASE=panel", "DB_USERNAME=panel", "DB_PASSWORD=panel-test",
			"CACHE_STORE=redis", "SESSION_DRIVER=redis", "QUEUE_CONNECTION=redis", "REDIS_HOST=cache", "MAIL_MAILER=log",
		},
		setup: `
$make = fn($name, $root) => app(\Pterodactyl\Contracts\Users\CreatesUsers::class)->create(['root_admin'=>$root,'email'=>$name.'@example.com','username'=>$name,'name_first'=>'A','name_last'=>'B','password'=>'correct-horse-1A']);
$admin = $make('operator', true); $owner = $make('owner', false);
$rights = []; foreach (\Pterodactyl\Services\Acl\Api\AdminAcl::getResourceList() as $name) { $rights['r_'.$name] = $name === 'servers' ? 3 : 1; }
$key = app(\Pterodactyl\Contracts\Api\CreatesApiKeys::class)->create(2, ['memo'=>'runtime','user_id'=>$admin->id,'allowed_ips'=>[]], $rights);
$owner->createToken('runtime', []);
$client = \Pterodactyl\Models\ApiKey::query()->where('user_id', $owner->id)->first();
\Pterodactyl\Models\Location::query()->create(['short'=>'test','long'=>'test']);
file_put_contents('/tmp/egg.json', getenv('EGG'));
$egg = app(\Pterodactyl\Contracts\Eggs\ImportsEggs::class)->import(new \Illuminate\Http\UploadedFile('/tmp/egg.json','egg.json','application/json',null,true));
echo json_encode(['application'=>$key->identifier.decrypt($key->token),'client'=>$client->identifier.decrypt($client->token),'user'=>(string)$owner->id,'egg'=>(string)$egg->id]);`,
		node: []string{"--locationId=1"},
	},
	{
		name: "pelican", panel: "ghcr.io/pelican/panel:v1.0.1", wings: "ghcr.io/pelican/wings:v1.0.0", subnet: "10.251.251",
		environment: []string{
			"APP_URL=http://panel", "APP_INSTALLED=true", "APP_ENV=production", "APP_KEY=base64:MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=",
			"XDG_DATA_HOME=/pelican-data", "DB_CONNECTION=sqlite", "DB_DATABASE=/pelican-data/database/database.sqlite", "QUEUE_CONNECTION=sync",
		},
		command: []string{"wings"},
		setup: `
\Illuminate\Support\Facades\Artisan::call('p:user:make', ['--email'=>'operator@example.com','--username'=>'operator','--password'=>'correct-horse-1A','--admin'=>1,'-n'=>true]);
\Illuminate\Support\Facades\Artisan::call('p:user:make', ['--email'=>'owner@example.com','--username'=>'owner','--password'=>'correct-horse-1A','--admin'=>0,'-n'=>true]);
$admin = \App\Models\User::where('username', 'operator')->first(); $owner = \App\Models\User::where('username', 'owner')->first();
$rights = []; foreach (\App\Models\ApiKey::DEFAULT_RESOURCE_NAMES as $name) { $rights[$name] = $name === 'server' ? 3 : 1; } $rights['egg'] = 3;
$key = app(\App\Services\Api\KeyCreationService::class)->setKeyType(\App\Models\ApiKey::TYPE_APPLICATION)->handle(['memo'=>'runtime','user_id'=>$admin->id,'allowed_ips'=>[],'permissions'=>$rights]);
$client = $owner->createToken('runtime', [])->accessToken;
$answer = \Illuminate\Support\Facades\Http::withToken($key->identifier.$key->token)->withHeaders(['Host'=>'panel'])->acceptJson()->withBody(getenv('EGG'), 'application/json')->post('http://127.0.0.1/api/application/eggs/import?format=json');
echo json_encode(['application'=>$key->identifier.$key->token,'client'=>$client->identifier.$client->token,'user'=>(string)$owner->id,'egg'=>(string)$answer->json('attributes.id')]);`,
		node: []string{"--maxCpu=0", "--overallocateCpu=0", "--daemonConnectingPort=8080"},
	},
}

type installation struct {
	t       *testing.T
	ctx     context.Context
	product product
	prefix  string
}

func TestPterodactyl(t *testing.T) { products[0].run(t) }

func TestPelican(t *testing.T) { products[1].run(t) }

func (item product) run(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	stack := &installation{t: t, ctx: ctx, product: item, prefix: "vontask-panel-" + item.name}
	stack.clean()
	t.Cleanup(stack.clean)
	keys := stack.start()
	stack.test(keys)
}

func (stack *installation) name(part string) string { return stack.prefix + "-" + part }

// root is where the engine keeps the shared volume. Wings needs the same path inside its container and outside.
func (stack *installation) root() string {
	return "/var/lib/docker/volumes/" + stack.name("data") + "/_data"
}

// docker fails the test unless the command succeeds, and never prints its arguments.
func (stack *installation) docker(input string, arguments ...string) string {
	stack.t.Helper()
	command := exec.CommandContext(stack.ctx, "docker", arguments...)
	command.Stdin = strings.NewReader(input)
	var output, failure bytes.Buffer
	command.Stdout, command.Stderr = &output, &failure
	if err := command.Run(); err != nil {
		stack.t.Fatalf("docker %s: %v\n%s\n%s", arguments[0], err, output.String(), failure.String())
	}

	return output.String()
}

// clean removes only what carries this installation's name, and the containers that Wings put on its network.
func (stack *installation) clean() {
	try := func(arguments ...string) string {
		output, _ := exec.Command("docker", arguments...).Output()

		return string(output)
	}
	ids := strings.Fields(try("ps", "-aq", "--filter", "name=^"+stack.prefix+"-"))
	ids = append(ids, strings.Fields(try("ps", "-aq", "--filter", "network="+stack.name("servers")))...)
	for _, id := range ids {
		try("rm", "-fv", id)
	}
	try("network", "rm", stack.name("servers"))
	try("network", "rm", stack.prefix)
	try("volume", "rm", stack.name("data"))
	try("rmi", image)
}

func (stack *installation) await(what string, arguments ...string) {
	stack.t.Helper()
	for limit := time.Now().Add(3 * time.Minute); ; time.Sleep(time.Second) {
		output, err := exec.CommandContext(stack.ctx, "docker", arguments...).CombinedOutput()
		if err == nil {
			return
		}
		if time.Now().After(limit) {
			stack.t.Fatalf("%s: %v\n%s", what, err, output)
		}
	}
}

func (stack *installation) start() map[string]string {
	stack.t.Helper()
	stack.docker(dockerfile, "build", "-q", "-t", image, "-")
	stack.docker("", "network", "create", stack.prefix)
	stack.docker("", "network", "create", "--subnet", stack.product.subnet+".0/24", stack.name("servers"))
	stack.docker("", "volume", "create", stack.name("data"))
	run := func(part, alias string, arguments ...string) {
		stack.docker("", append([]string{"run", "-d", "--name", stack.name(part), "--network", stack.prefix, "--network-alias", alias}, arguments...)...)
	}
	if stack.product.database {
		run("database", "database", "-e", "MARIADB_DATABASE=panel", "-e", "MARIADB_USER=panel", "-e", "MARIADB_PASSWORD=panel-test",
			"-e", "MARIADB_RANDOM_ROOT_PASSWORD=yes", "--tmpfs", "/var/lib/mysql", "mariadb:11.4")
		run("cache", "cache", "redis:7.4-alpine")
		stack.await("the database starts", "exec", stack.name("database"), "healthcheck.sh", "--connect", "--innodb_initialized")
	}
	var environment []string
	for _, pair := range stack.product.environment {
		environment = append(environment, "-e", pair)
	}
	run("panel", "panel", append(environment, stack.product.panel)...)
	panel := stack.name("panel")
	stack.await("the panel starts", "exec", panel, "curl", "-fsS", "-o", "/dev/null", "-H", "Host: panel", "http://127.0.0.1/up")
	stack.docker("", "exec", panel, "php", "artisan", "migrate", "--force", "--seed")

	egg, err := os.ReadFile(filepath.Join("..", "..", "deploy", "panel", "pterodactyl-egg.json"))
	if err != nil {
		stack.t.Fatal(err)
	}
	variable := `"variables": [{"name": "Greeting", "description": "", "env_variable": "GREETING", "default_value": "", ` +
		`"user_viewable": true, "user_editable": false, "rules": "nullable|string", "field_type": "text"}]`
	text := strings.Replace(string(egg), `"variables": []`, variable, 1)
	output := stack.docker("", "exec", "-e", "EGG="+text, panel, "php", "artisan", "tinker", "--execute="+stack.product.setup)
	keys := map[string]string{}
	if err := json.Unmarshal([]byte(output[max(strings.LastIndex(output, "{"), 0):]), &keys); err != nil || keys["egg"] == "" {
		stack.t.Fatalf("the panel's setup did not print its keys: %v", err)
	}

	node := []string{
		"exec", panel, "php", "artisan", "p:node:make", "-n", "--name=test", "--description=test", "--fqdn=wings", "--public=1",
		"--scheme=http", "--proxy=0", "--maintenance=0", "--maxMemory=4096", "--overallocateMemory=0", "--maxDisk=10000",
		"--overallocateDisk=0", "--uploadSize=100", "--daemonListeningPort=8080", "--daemonSFTPPort=2022",
		"--daemonBase=" + stack.root() + "/volumes",
	}
	stack.docker("", append(node, stack.product.node...)...)
	namespace := map[string]string{"pterodactyl": `\Pterodactyl`, "pelican": `\App`}[stack.product.name]
	stack.docker("", "exec", panel, "php", "artisan", "tinker", "--execute="+
		`foreach (range(`+first+`, `+first+`+3) as $port) `+namespace+`\Models\Allocation::query()->forceCreate(['node_id'=>1,'ip'=>'0.0.0.0','port'=>$port]);`)
	stack.wings(stack.docker("", "exec", panel, "php", "artisan", "p:node:configuration", "1"))

	return keys
}

// wings keeps every directory below the shared volume and uses the network that clean finds.
func (stack *installation) wings(configuration string) {
	root := stack.root()
	replacement := "  data: " + root + "/volumes\n  root_directory: " + root + "\n  log_directory: " + root + "/log\n  archive_directory: " +
		root + "/archives\n  backup_directory: " + root + "/backups\n  tmp_directory: " + root + "/tmp\n" +
		"  machine_id: {enabled: true, directory: " + root + "/machine-id}\n  passwd: {enabled: false, directory: " + root + "/passwd}\n" +
		"  user: {passwd: {directory: " + root + "/passwd}}"
	configuration = regexp.MustCompile(`(?m)^  data: .*$`).ReplaceAllLiteralString(configuration, replacement)
	gateway, name := stack.product.subnet+".1", stack.name("servers")
	configuration += "\ndocker:\n  network:\n    name: " + name + "\n    network_mode: " + name + "\n    interface: " + gateway +
		"\n    interfaces:\n      v4: {subnet: " + stack.product.subnet + ".0/24, gateway: " + gateway + "}\n"
	volume := stack.name("data") + ":" + root
	stack.docker(configuration, "run", "--rm", "-i", "-v", volume, "busybox:1.37.0", "sh", "-c",
		"cd "+root+" && mkdir -p volumes log archives backups tmp passwd machine-id && cat > config.yml")
	arguments := []string{
		"run", "-d", "--name", stack.name("wings"), "--network", stack.prefix, "--network-alias", "wings",
		"-v", "/var/run/docker.sock:/var/run/docker.sock", "-v", volume,
		"-e", "WINGS_UID=988", "-e", "WINGS_GID=988", "-e", "WINGS_USERNAME=" + stack.product.name, stack.product.wings,
	}
	stack.docker("", append(append(arguments, stack.product.command...), "--config", root+"/config.yml")...)
	stack.await("Wings starts", "run", "--rm", "--network", stack.prefix, "busybox:1.37.0", "nc", "-z", "wings", "8080")
}

// test runs the agent's own tests in a container, because an agent needs the volumes and the panel's network.
func (stack *installation) test(keys map[string]string) {
	stack.t.Helper()
	parent, err := filepath.Abs(filepath.Join("..", "..", ".data"))
	if err != nil {
		stack.t.Fatal(err)
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		stack.t.Fatal(err)
	}
	directory, err := os.MkdirTemp(parent, "panel-test-")
	if err != nil {
		stack.t.Fatal(err)
	}
	stack.t.Cleanup(func() { _ = os.RemoveAll(directory) })
	binary := filepath.Join(directory, "agent.test")
	architecture := strings.TrimSpace(stack.docker("", "version", "--format", "{{.Server.Arch}}"))
	build := exec.CommandContext(stack.ctx, "go", "test", "-c", "-tags", "panel", "-o", binary, "../../internal/agent")
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+architecture, "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		stack.t.Fatalf("build the tests: %v\n%s", err, output)
	}

	filter := "^TestRealPanel"
	if chosen := os.Getenv("PANEL_RUN"); chosen != "" {
		filter = chosen
	}
	runner := stack.name("runner")
	arguments := []string{
		"create", "--name", runner, "--network", stack.prefix, "-v", "/var/run/docker.sock:/var/run/docker.sock",
		"-v", stack.name("data") + ":" + stack.root(),
	}
	settings := map[string]string{
		"PANEL_PRODUCT": stack.product.name, "PANEL_URL": "http://panel", "PANEL_NODE": "1", "PANEL_USER": keys["user"], "PANEL_EGG": keys["egg"],
		"PANEL_VOLUMES": stack.root() + "/volumes", "PANEL_IMAGE": image, "PANEL_CONTAINER": stack.name("panel"), "PANEL_PORT": first,
		"PANEL_APPLICATION_KEY": keys["application"], "PANEL_CLIENT_KEY": keys["client"],
	}
	// Only the names become arguments. Docker takes the values from its own environment.
	create := exec.CommandContext(stack.ctx, "docker")
	create.Env = os.Environ()
	for name, value := range settings {
		arguments = append(arguments, "-e", name)
		create.Env = append(create.Env, name+"="+value)
	}
	create.Args = append(create.Args, append(arguments, "busybox:1.37.0", "/agent.test", "-test.v", "-test.timeout=15m", "-test.run="+filter)...)
	if output, err := create.CombinedOutput(); err != nil {
		stack.t.Fatalf("create the runner: %v\n%s", err, output)
	}
	if err := os.Chmod(binary, 0o755); err != nil {
		stack.t.Fatal(err)
	}
	stack.docker("", "cp", binary, runner+":/agent.test")
	output, err := exec.CommandContext(stack.ctx, "docker", "start", "-a", runner).CombinedOutput()
	stack.t.Logf("%s", output)
	if err != nil {
		logs, _ := exec.Command("docker", "logs", "--tail", "60", stack.name("wings")).CombinedOutput()
		stack.t.Fatalf("the agent's tests failed: %v\nWings:\n%s", err, logs)
	}
}
