// Package egg converts Eggs, which describe applications for Pterodactyl and Pelican, into templates. An Egg is
// untrusted input. Converting one runs nothing, downloads nothing, and follows none of its addresses.
package egg

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/template"
)

// ErrInvalid reports input that is not an Egg of a known version.
var ErrInvalid = errors.New("invalid Egg")

const (
	// SizeLimit bounds an Egg in bytes.
	SizeLimit = 1 << 20

	// DefaultPort is the port of the application when the caller names none.
	DefaultPort = 25565

	// home and staging are where both panels show the files to the application and to the installation.
	home = "/home/container"

	staging = "/mnt/server"

	portName = "primary"

	startupName = "STARTUP"

	// patience replaces the default readiness timeout, because neither panel has one.
	patience = 900

	// allotment is the memory in bytes until the application sets its own.
	allotment = 1 << 30

	textLimit = 2000
)

// Outcome says what became of one part of an Egg.
type Outcome string

const (
	// Converted means that the template behaves as the Egg did.
	Converted Outcome = "converted"

	// Changed means that something behaves differently or needs a decision.
	Changed Outcome = "changed"

	// Unsupported means that this part has no effect.
	Unsupported Outcome = "unsupported"
)

// Finding reports one part of an Egg. Field is its place in the Egg.
type Finding struct {
	Outcome Outcome `json:"outcome"`

	Field string `json:"field"`

	Message string `json:"message"`
}

// Conversion is a template made from an Egg.
type Conversion struct {
	// Version is the export version, such as PTDL_v2.
	Version string

	Name string

	Description string

	Definition template.Definition

	// Variables maps each environment variable name in the Egg to its template variable name.
	Variables map[string]string

	Findings []Finding

	environment map[string]string
}

// converter collects the parts of a template.
type converter struct {
	source *object

	port int

	workload release.Workload

	// variables maps the name in the environment to its declaration.
	variables map[string]template.Variable

	// names maps each environment variable name to its declaration name.
	names map[string]string

	order []string

	findings []Finding
}

// versions lists every export version of both panels. Pelican reads those of Pterodactyl as well.
var versions = []string{"PTDL_v1", "PTDL_v2", "PLCN_v1", "PLCN_v2", "PLCN_v3"}

var placeholder = regexp.MustCompile(`\{\{\s*([\w.-]+)\s*\}\}`)

// Convert turns an Egg into a template definition. Port is the one the application listens on, or zero for the default.
func Convert(content []byte, port int) (Conversion, error) {
	if len(content) > SizeLimit {
		return Conversion{}, fmt.Errorf("%w: it is larger than 1 MiB", ErrInvalid)
	}

	if !utf8.Valid(content) {
		return Conversion{}, fmt.Errorf("%w: it is not valid UTF-8", ErrInvalid)
	}

	source, err := readDocument(content)

	if err != nil {
		return Conversion{}, err
	}

	version := asText(source.find("meta", "version"))

	if !slices.Contains(versions, version) {
		return Conversion{}, fmt.Errorf(
			"%w: meta.version must be one of %s", ErrInvalid, strings.Join(versions, ", "),
		)
	}

	name := clip(asText(source.find("name")), 100)

	if name == "" {
		return Conversion{}, fmt.Errorf("%w: it has no name", ErrInvalid)
	}

	if port == 0 {
		port = DefaultPort
	}

	converter := &converter{
		source: source, port: port, variables: map[string]template.Variable{}, names: map[string]string{},
	}

	converter.declare()
	converter.furnish()

	if err := converter.choose(); err != nil {
		return Conversion{}, err
	}

	converter.launch()
	converter.install()
	converter.watch()
	converter.halt()
	converter.configure()
	converter.dismiss()

	definition, err := converter.build()

	return Conversion{
		Version:     version,
		Name:        name,
		Description: clip(asText(source.find("description")), textLimit),
		Definition:  definition,
		Variables:   converter.names,
		Findings:    converter.findings,
		environment: converter.workload.Environment,
	}, err
}

func (converter *converter) report(outcome Outcome, field string, format string, values ...any) {
	message := fmt.Sprintf(format, values...)

	converter.findings = append(converter.findings, Finding{Outcome: outcome, Field: clip(field, 200), Message: message})
}

// build checks the result as if somebody had written it, so that no Egg can produce what the API would refuse.
func (converter *converter) build() (template.Definition, error) {
	var definition template.Definition

	workload, err := json.Marshal(converter.workload)

	if err != nil {
		return definition, fmt.Errorf("encode workload: %w", err)
	}

	definition.Workload = workload

	for _, name := range converter.order {
		definition.Variables = append(definition.Variables, converter.variables[name])
	}

	content, err := json.Marshal(definition)

	if err != nil {
		return definition, fmt.Errorf("encode definition: %w", err)
	}

	if definition, err = template.Parse(content); err != nil {
		return definition, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	for _, violation := range resolve.CheckTemplate(definition) {
		return definition, fmt.Errorf("%w: %s: %s", ErrInvalid, violation.Path, violation.Message)
	}

	return definition, nil
}

// accepts reports whether a part of a workload would be valid on its own.
func accepts(part release.Workload) bool {
	content, err := json.Marshal(part)

	return err == nil && len(resolve.CheckTemplate(template.Definition{Workload: content})) == 0
}

// furnish sets what both panels supply to every application.
func (converter *converter) furnish() {
	converter.workload.Mount = home
	converter.workload.Resources.MemoryBytes = allotment

	converter.workload.Ports = []release.Port{
		{Name: portName, Container: converter.port, Protocol: "tcp"},
		{Name: portName + "-udp", Container: converter.port, Protocol: "udp"},
	}

	converter.workload.PanelVariables = true
	converter.workload.Environment = map[string]string{}

	for _, name := range converter.order {
		converter.workload.Environment[name] = "${" + converter.variables[name].Name + "}"
	}

	// Without a default, the variable may stay empty, and the machine's time zone is the better answer.
	if zone, declared := converter.variables[zoneName]; declared && zone.Default != nil {
		converter.workload.Environment["TZ"] = converter.workload.Environment[zoneName]
	}

	converter.report(
		Converted, "environment",
		"The application receives the variables that the panels set for every server, such as SERVER_PORT, "+
			"SERVER_MEMORY, and P_SERVER_UUID. They follow the limits, the ports, and the identity of each instance.",
	)

	converter.report(
		Changed, "ports",
		"An Egg does not say which ports it uses. The application listens on port %d for TCP and UDP. Each instance "+
			"gets its own port on the machine, so a server that announces its port needs a fixed host port.",
		converter.port,
	)

	converter.report(
		Changed, "resources",
		"An Egg does not say how much memory it needs. The template sets 1 GiB, which each application can replace.",
	)
}

func (converter *converter) choose() error {
	var names, images []string

	for _, name := range asObject(converter.source.find("docker_images")).names {
		names = append(names, name)
		images = append(images, asText(converter.source.find("docker_images", name)))
	}

	field := "docker_images"

	// The older form has either one image or a list without names.
	if listed := asList(converter.source.find("images")); len(images) == 0 && len(listed) > 0 {
		field = "images"

		for _, image := range listed {
			names = append(names, asText(image))
			images = append(images, asText(image))
		}
	}

	if image := asText(converter.source.find("image")); len(images) == 0 && !strings.HasPrefix(image, "data:") {
		field = "image"
		names = append(names, image)
		images = append(images, image)
	}

	if len(images) == 0 || images[0] == "" || !accepts(release.Workload{Image: images[0]}) {
		return fmt.Errorf("%w: it names no usable image", ErrInvalid)
	}

	converter.workload.Image = images[0]

	converter.report(Converted, field, "The application uses %s.", clip(images[0], 200))

	for index := 1; index < len(images); index++ {
		converter.report(
			Changed, field+"."+names[index],
			"A template has one image. Set image in the workload of an application to use %s.", clip(images[index], 200),
		)
	}

	return nil
}

func (converter *converter) launch() {
	field := "startup"
	startup := asText(converter.source.find(field))
	commands := asObject(converter.source.find("startup_commands"))

	if len(commands.names) > 0 {
		field = "startup_commands." + commands.names[0]
		startup = asText(commands.fields[commands.names[0]])

		for _, name := range commands.names[1:] {
			converter.report(
				Unsupported, "startup_commands."+name,
				"A template has one startup command. Set STARTUP in the environment of an application to use this one.",
			)
		}
	}

	if strings.TrimSpace(startup) == "" || strings.ContainsRune(startup, 0) {
		converter.report(Changed, field, "There is no startup command, so the image decides what runs.")

		return
	}

	command, unknown := convertStartup(startup, converter.workload.Environment)

	for _, key := range unknown {
		converter.report(Unsupported, field, "Runtime has no value for {{%s}}, which stays empty.", key)
	}

	converter.workload.Environment[startupName] = command

	converter.report(
		Converted, field,
		"The image receives the command in STARTUP, as it does from both panels. An image that does not read STARTUP "+
			"needs a command in the workload.",
	)
}

// ConvertStartup converts the startup command of one server of this Egg. It also returns the placeholders that have no
// value here and stay empty.
func (conversion Conversion) ConvertStartup(startup string) (string, []string) {
	return convertStartup(startup, conversion.environment)
}

func convertStartup(startup string, environment map[string]string) (string, []string) {
	var unknown []string

	command := placeholder.ReplaceAllStringFunc(startup, func(found string) string {
		key := placeholder.FindStringSubmatch(found)[1]
		name, known := translateKey(key, environment)

		if !known {
			unknown = append(unknown, key)

			return ""
		}

		return "{{" + name + "}}"
	})

	// What is written like a reference is meant for the shell of the image.
	return strings.ReplaceAll(command, "${", "$${"), unknown
}

// translateKey returns the name in the environment that a placeholder stands for.
func translateKey(key string, environment map[string]string) (string, bool) {
	switch key {
	case "server.build.default.port", "server.allocations.default.port":
		return "SERVER_PORT", true
	case "server.build.default.ip", "server.allocations.default.ip":
		return "SERVER_IP", true
	case "server.build.memory", "server.build.memory_limit":
		return "SERVER_MEMORY", true
	case "server.uuid":
		return "P_SERVER_UUID", true
	}

	for _, prefix := range []string{"server.build.environment.", "server.build.env.", "server.environment.", "env."} {
		if name, found := strings.CutPrefix(key, prefix); found {
			key = name

			break
		}
	}

	name := strings.ToUpper(key)

	if _, declared := environment[name]; declared {
		return name, true
	}

	_, known := resolve.PanelEnvironment()[name]

	return name, known
}

func (converter *converter) install() {
	const field = "scripts.installation"

	section := asObject(converter.source.find("scripts", "installation"))
	script := strings.ReplaceAll(asText(section.find("script")), "\r\n", "\n")

	if strings.TrimSpace(script) == "" {
		converter.report(Converted, field, "There is no installation script, so nothing is installed.")

		return
	}

	image := strings.TrimSpace(asText(section.find("container")))
	shell := strings.TrimSpace(asText(section.find("entrypoint")))
	command := strings.Fields(shell)
	user := "0:0"

	if len(command) == 0 {
		command = []string{"ash"}
	}

	procedure := release.Procedure{
		Image:       image,
		Command:     command,
		Script:      script,
		User:        user,
		Mount:       staging,
		Environment: map[string]string{},
	}

	if image == "" {
		converter.report(
			Changed, field+".container",
			"The Egg names no installation image, so the installation uses the image of the application.",
		)
	} else {
		converter.report(
			Converted, field+".container", "The installation runs in %s.", clip(image, 200),
		)
	}

	if shell == "" {
		converter.report(
			Changed, field+".entrypoint",
			"The Egg names no installation shell, so the installation runs with ash.",
		)
	} else {
		converter.report(
			Converted, field+".entrypoint", "The installation runs with %s.", clip(shell, 200),
		)
	}

	override := strings.TrimSpace(asText(section.find("user")))

	if override != "" {
		if release.ValidUser(override) {
			procedure.User = override

			converter.report(Converted, field+".user", "The installation runs as %s.", clip(override, 200))
		} else {
			converter.report(
				Unsupported, field+".user",
				"The installation user %q is not a numeric user or user:group, so the installation runs as root.",
				clip(override, 200),
			)
		}
	}

	for _, name := range section.names {
		if slices.Contains([]string{"script", "container", "entrypoint", "user"}, name) {
			continue
		}

		converter.report(
			Unsupported, field+"."+name, "Runtime's installation procedure has no equivalent for this setting.",
		)
	}

	usable := accepts(release.Workload{Install: &procedure})

	// The variables that these refer to are checked with the finished template.
	maps.Copy(procedure.Environment, converter.workload.Environment)

	if !usable {
		converter.report(
			Unsupported, field, "The script is longer than 64 KiB, or its image or entry point cannot be used. "+
				"The template installs nothing.",
		)

		return
	}

	converter.workload.Install = &procedure

	converter.report(
		Converted, field,
		"The script was not run. It runs in a container of its own when the first release is deployed. Read it first.",
	)

	converter.report(
		Changed, field,
		"The script always starts with an empty directory, must finish within %d minutes, and has failed when it ends "+
			"with an error. Both panels ignore how it ends.", release.ProcedureTimeout/60,
	)
}

func (converter *converter) dismiss() {
	for _, part := range []struct {
		names []string

		message string
	}{
		{[]string{"features"}, "Dialogs of the panels for these features do not exist."},
		{[]string{"file_denylist"}, "Everybody who may use the files of an instance sees all of them."},
		{[]string{"config", "logs"}, "The console shows what the application writes to its output, not its log files."},
		{[]string{"meta", "update_url"}, "Runtime never fetches a newer Egg. Import it to create the next version."},
		{[]string{"tags"}, "Templates have no tags."},
		{[]string{"icon"}, "Templates have no icon."},
	} {
		value := converter.source.find(part.names...)

		if text, ok := value.(string); ok && strings.HasPrefix(strings.TrimSpace(text), "{") {
			value, _ = readJSON([]byte(text))
		}

		if asText(value) == "" && len(asList(value)) == 0 && len(asObject(value).names) == 0 {
			continue
		}

		converter.report(Unsupported, strings.Join(part.names, "."), "%s", part.message)
	}
}

// clip shortens text and removes control characters, which the interface could not show.
func clip(text string, limit int) string {
	text = strings.Map(func(letter rune) rune {
		if letter < ' ' && letter != '\n' && letter != '\t' || letter == 0x7f {
			return -1
		}

		return letter
	}, text)

	letters := []rune(strings.TrimSpace(text))

	if len(letters) > limit {
		letters = append(letters[:limit-1], '…')
	}

	return string(letters)
}
