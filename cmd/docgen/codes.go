package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// shown is how many different messages a row quotes. A code such as not_found has one for every kind of resource.
const shown = 3

const ellipsis = "…"

var verb = regexp.MustCompile(`%[+#]?[a-z]`)

// explanations describes the codes whose message depends on the request or comes from an agent.
var explanations = map[string]string{
	"not_found":       "The resource does not exist, or you may not see it. Runtime does not say which.",
	"forbidden":       "You may see the resource, but lack the permission that the message names.",
	"invalid_request": "The request is malformed. The message or `details` names the field.",

	"approval_required":    "A policy demands an approval that is missing. The details list what is needed.",
	"protocol_unsupported": "The agent and the server speak different versions of the protocol. Update the older one.",
	"scope_archived":       "The application or group is archived. Restore it first.",
	"update_blocked":       "Something prevents the update of Runtime. The preview lists every blocker.",
	"scope_cycle":          "The group would contain itself. The details show the path.",
	"scope_in_use":         "Instances still exist here. Remove them first.",
	"version_in_use":       "Activations, the active theme, or other users still use this version. The details name them.",
	"activation_in_use":    "An active plugin depends on this activation. Deactivate the dependant first.",
	"dependency_conflict":  "The change would leave a plugin without a dependency it requires. The details name the dependants.",
	"invalid_settings":     "A setting does not match the manifest of the activation. The message names the setting.",
	"extension_degraded":   "The plugin backend failed repeatedly or its circuit is open. Try again later or retry it from the plugin settings.",

	"credential_required": "The Git mirror was redirected and has no credential for its new address. Enter one.",
	"mirror_changed":      "The mirror has another address than the recovery. Create a new recovery.",

	"branding_changed":         "Somebody changed the branding since you read it. Read it again before saving.",
	"branding_image_refused":   "The image is not an accepted PNG, WebP, SVG, or ICO, or it fails a size or safety check.",
	"branding_image_too_large": "The image is larger than the 512 KiB limit for branding images.",

	"archive_invalid":    "The archive cannot be read, or contains a path that leaves the folder.",
	"fetch_failed":       "The source of the file refused the request, answered with an error, or could not be reached.",
	"fetch_timeout":      "The source of the file did not answer, or stopped sending, within its time limit.",
	"file_changed":       "Somebody changed the file since you read it. Load it again.",
	"file_exists":        "Something already exists at this path.",
	"file_not_found":     "The path does not exist in the instance.",
	"file_too_large":     "The file is too large for this action.",
	"filter_invalid":     "A filter of the file search is not valid.",
	"insufficient_space": "The disk of the machine has too little space.",
	"instance_busy":      "An operation is running on the instance. Try again when it has ended.",
	"instance_importing": "Data is being imported into the instance. Finish or cancel the import first.",
	"instance_stopped":   "The instance has to be running for this action.",
	"mode_invalid":       "The mode is not between `000` and `777`.",
	"not_deployed":       "Nothing has been deployed to this instance yet.",
	"path_invalid":       "The path is not valid.",
	"path_kind":          "The path is a folder where a file is needed, or the reverse.",
	"path_linked":        "The path leads through a link, which Runtime does not follow.",
	"path_managed":       "The file belongs to a release. Change it in the configuration instead.",
	"path_special":       "The path is neither a regular file nor a folder.",
	"path_protected":     "A template or a policy protects the path from you.",
	"quota_exceeded":     "A quota leaves no room for this. The details name the resource and the limit.",
	"redirect_limit":     "The source of the file redirects more than five times.",
	"secret_protected":   "The file contains secrets, which you may not reveal.",
	"session_ended":      "The connection to the instance has ended. Open it again.",
	"session_limit":      "Too many consoles or file views are open.",
	"transfer_ended":     "The transfer has already finished, failed, expired, or been cancelled.",
	"unsupported":        "What the instance runs with cannot do this.",
	"url_credentials":    "The address contains a user or a password. Remove them.",
	"url_invalid":        "The address is malformed.",
	"url_scheme":         "The address has to begin with `http://` or `https://`.",
	"volume_missing":     "The workload does not have this volume.",
}

// indirect lists the codes that the server chooses in a variable, where the search cannot find them.
var indirect = map[string]refusal{
	"asset_storage_missing": {
		statuses: map[int]bool{http.StatusServiceUnavailable: true},
		messages: []string{"This installation has no asset storage configured."},
	},
	"configuration_invalid": {
		statuses: map[int]bool{http.StatusUnprocessableEntity: true},
		messages: []string{"The configuration has several different problems. The details list each of them."},
	},
	"conversion_blocked": {
		statuses: map[int]bool{http.StatusUnprocessableEntity: true},
		messages: []string{"Nothing was converted. The details name each variable that prevents it."},
	},
	"storage_missing": {
		statuses: map[int]bool{http.StatusServiceUnavailable: true},
		messages: []string{"This installation has no storage configured for this purpose."},
	},
}

// operations explains the codes of failed operations, which the agent and the server record.
var operations = map[string]string{
	"abandoned":            "The agent was stopped and gave the work up, so that it could be attempted again.",
	"adoption_required":    "The machine has an instance that belongs to another agent. Adopt it if that is intended.",
	"agent_revoked":        "The agent was revoked while the operation was waiting or running.",
	"approval_required":    "An approval that the change needed was missing or no longer valid.",
	"archive_invalid":      "The archive cannot be read, or contains something that Runtime does not unpack.",
	"attempts_exhausted":   "Several attempts were interrupted, so Runtime stopped trying.",
	"backup_missing":       "The archive of the backup is no longer available.",
	"cancelled":            "Somebody cancelled the operation.",
	"change_hook_failed":   "A change hook that requires a rollback failed, so the previous files were put back.",
	"data_occupied":        "The instance already has data, and the import was not allowed to replace it.",
	"deployment_stopped":   "The rollout ended before it reached this instance.",
	"digest_mismatch":      "The data that arrived differs from what was recorded, so it was not used.",
	"drain_failed":         "A hook could not prepare the instance for being stopped. The application was left running.",
	"evidence_unavailable": "The agent could not record what it was about to do, so it did nothing.",
	"hook_failed":          "A hook reported an error.",
	"hook_interrupted":     "A hook was interrupted, and may have taken effect.",
	"hook_refused":         "The administrator of the machine has not allowed this hook or destination.",
	"hook_timed_out":       "A hook took longer than its limit.",
	"import_completed":     "The import had already finished, so there was nothing left to cancel.",
	"install_failed":       "The procedure that prepares a new instance failed.",
	"instance_damaged":     "The agent's record of the instance does not match what it found on the machine.",
	"instance_importing":   "An import into the instance is unfinished. Finish or cancel it first.",
	"instance_moving":      "The instance is moving between machines. Try again after the move.",
	"instance_present":     "The instance that owns the data still exists on this machine.",
	"instance_removed":     "The instance is being removed.",
	"instance_running":     "The instance has to be stopped first.",
	"insufficient_space":   "The disk of the machine has too little space. Nothing was changed.",
	"internal":             "An unexpected error. The log of the agent has the details.",
	"interrupted":          "The operation was interrupted before it ended.",
	"invalid_release":      "The agent cannot use this release, for example because its workload is incomplete.",
	"lease_expired":        "The agent lost contact with the server for too long and stopped working on the operation.",
	"lease_lost":           "The server gave the operation to a later attempt.",
	"limit_exceeded":       "The files of the instance exceed the limit of its workload.",
	"networks_exhausted":   "No address range is left for another network. Extend `RUNTIME_NETWORK_RANGES`.",
	"not_deployed":         "Nothing has been deployed to this instance yet.",
	"not_running":          "Change hooks tell a running application about its files, and this one is not running.",
	"outcome_unknown":      "An interrupted attempt may have taken effect. Check the instance before you repeat it.",
	"owner_unassignable":   "The agent does not run as root, so it cannot give the files to the user of the application.",
	"owner_unknown":        "The user of the application is known only by name. Name an owner by number.",
	"path_invalid":         "The path is not valid.",
	"path_obstructed":      "A folder, a link, or something else that Runtime may not replace is at the path of a file.",
	"placement_superseded": "The instance was assigned again in the meantime, so this agent may no longer change it.",
	"port_conflict":        "Another program on the machine uses the port.",
	"ports_exhausted":      "No port is free in the range of the agent. Extend `RUNTIME_PORT_RANGE`.",
	"preparation_failed":   "The files or the image could not be prepared. The running application was not touched.",
	"procedure_timed_out":  "An installation or upgrade took longer than its limit.",
	"promotion_failed":     "The new files could not be put in place. The previous ones were restored.",
	"provider_failed":      "Docker or the panel reported an error, which the message repeats.",
	"restore_failed":       "The previous release did not become ready either. The instance needs your attention.",
	"settings_failed":      "The settings that Runtime controls could not be applied to the instance.",
	"source_changed":       "Something wrote to the directory during the final pass of an import.",
	"source_missing":       "The directory to import does not exist on the machine.",
	"source_refused":       "The directory is not beneath an allowed one, or holds a link that leaves it or a special file.",
	"start_failed":         "The application did not start, or was not ready in time.",
	"superseded":           "A later command or deployment replaced this one.",
	"tree_invalid":         "The copy differs from what was written, so it was not used.",
	"unsupported":          "What the instance runs with cannot do what the workload demands.",
	"upgrade_failed":       "The upgrade procedure failed.",
	"validation_failed":    "A hook found a problem with the new release.",
	"variable_undefined":   "A file refers to a variable that has no value.",
	"volume_missing":       "The workload or the machine does not have this volume.",
	"volume_occupied":      "The instance already has data in this volume.",
}

// violations explains why configuration cannot be published or released.
var violations = map[string]string{
	"document_too_large":   "The file or override is too large to apply. Use a whole file instead.",
	"duplicate_entry":      "A place has two entries for the same path.",
	"invalid_entry":        "An entry is incomplete or contradicts itself.",
	"invalid_input":        "The configuration could not be read in this combination.",
	"invalid_patch":        "The override itself is malformed.",
	"invalid_path":         "A path is absolute, leaves the directory, or contains forbidden characters.",
	"invalid_workload":     "The workload contains an unknown field or a value that is not allowed.",
	"workload_incomplete":  "The workload of an application has no image, although what its deployment target runs with needs one.",
	"mandatory_override":   "The entry contradicts a mandatory one further up. The message names the place.",
	"patch_conflict":       "The inherited file no longer contains what the override was written for.",
	"patch_on_asset":       "An asset cannot be overridden.",
	"patch_without_base":   "An override has no inherited file to which it could apply.",
	"path_conflict":        "One path would have to be a file and a folder, or is managed twice.",
	"secret_in_setting":    "A secret is used in a setting of the workload where its value would be visible.",
	"template_unavailable": "The version of the template does not exist.",
	"unsupported_document": "The file cannot be overridden without the risk of damaging it. Use a whole file instead.",
	"unsupported_format":   "Runtime cannot override files of this format.",
	"unsupported_value":    "The format of the file has no way to express this value.",
	"variable_invalid":     "The value does not follow the rules that the template sets for the variable.",
	"variable_required":    "The template needs a value for this variable.",
	"variable_reserved":    "Names that begin with `runtime.` belong to Runtime.",
	"variable_undefined":   "A file or setting refers to a variable that has no value.",
}

// refusal is one code that the API can answer with.
type refusal struct {
	statuses map[int]bool

	messages []string
}

// survey collects refusals from the source of the server, so that the page cannot miss one or keep an obsolete one.
type survey struct {
	constants map[string]string

	refusals map[string]*refusal

	packages map[string][]*ast.File
}

// writeCodes renders the error codes from the places in the server that create them.
func writeCodes(directory string) error {
	found := &survey{
		constants: map[string]string{},
		refusals:  map[string]*refusal{},
		packages:  map[string][]*ast.File{},
	}

	if err := found.read("internal"); err != nil {
		return err
	}

	found.collect()

	for code, entry := range indirect {
		found.refusals[code] = &entry
	}

	if len(found.refusals) < 100 {
		return fmt.Errorf("only %d error codes were found, so the search no longer fits the source", len(found.refusals))
	}

	recorded, err := found.keys("internal/control/fleet", "recognised")

	if err != nil {
		return err
	}

	if err := compare("operations", operations, recorded); err != nil {
		return err
	}

	var resolved []string

	for name, value := range found.constants {
		if strings.HasPrefix(name, "internal/resolve.Code") || strings.HasPrefix(name, "internal/patch.Code") {
			resolved = append(resolved, value)
		}
	}

	if err := compare("violations", violations, resolved); err != nil {
		return err
	}

	page := &strings.Builder{}

	writePageHeader(
		page, "Error codes", "Every code with which the API, a deployment, or a check can refuse something.", 50,
	)

	fmt.Fprintln(page, "Every error has a code that stays the same while its message can be reworded. Programs should "+
		"therefore decide on the code, and treat one that they do not know according to the HTTP status. The client "+
		"shows the message, and the code with `-o json`.")
	fmt.Fprintln(page)
	fmt.Fprintln(page, "This page is generated from the source of the server. "+
		"[Troubleshooting](/docs/runtime/reference/troubleshooting) explains what to do about the most frequent problems.")
	fmt.Fprintln(page)
	writeTable(page, "Configuration that cannot be published", "The preview of a draft and a release name these "+
		"problems together with the place that causes them.", violations)
	writeTable(page, "Operations that failed", "These codes appear in an operation and in the audit log. The message "+
		"of the deployment adds the details.", operations)

	fmt.Fprintln(page, "## Answers of the API")
	fmt.Fprintln(page)
	fmt.Fprintf(page, "An ellipsis stands for a part that depends on the request. If a code has many messages, %d are "+
		"shown.\n\n", shown)
	fmt.Fprintln(page, "| Code | Status | Message |")
	fmt.Fprintln(page, "| --- | --- | --- |")

	var missing []string

	for _, code := range slices.Sorted(maps.Keys(found.refusals)) {
		entry := found.refusals[code]
		text := explanations[code]

		if text == "" {
			text = tableCell(strings.Join(entry.messages[:min(len(entry.messages), shown)], " "))
		}

		if text == "" {
			missing = append(missing, code)
		}

		fmt.Fprintf(page, "| `%s` | %s | %s |\n", code, entry.status(), text)
	}

	if len(missing) > 0 {
		return fmt.Errorf("cmd/docgen/codes.go has to explain the error codes %s", strings.Join(missing, ", "))
	}

	return os.WriteFile(filepath.Join(directory, "error-codes.md"), []byte(page.String()), 0o644)
}

func writeTable(page *strings.Builder, title, introduction string, rows map[string]string) {
	fmt.Fprintf(page, "## %s\n\n%s\n\n| Code | Meaning |\n| --- | --- |\n", title, introduction)

	for _, code := range slices.Sorted(maps.Keys(rows)) {
		fmt.Fprintf(page, "| `%s` | %s |\n", code, rows[code])
	}

	fmt.Fprintln(page)
}

// compare fails when a table here and the source no longer name the same codes.
func compare(table string, rows map[string]string, codes []string) error {
	for _, code := range codes {
		if rows[code] == "" {
			return fmt.Errorf("the code %s is missing from %s in cmd/docgen/codes.go", code, table)
		}
	}

	for code := range rows {
		if !slices.Contains(codes, code) {
			return fmt.Errorf("the code %s in %s of cmd/docgen/codes.go no longer exists", code, table)
		}
	}

	return nil
}

func (entry *refusal) status() string {
	var texts []string

	for _, status := range slices.Sorted(maps.Keys(entry.statuses)) {
		texts = append(texts, strconv.Itoa(status))
	}

	return strings.Join(texts, ", ")
}

// read parses every package, because a code can be a constant of another one.
func (found *survey) read(root string) error {
	files := token.NewFileSet()

	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		folder := filepath.ToSlash(filepath.Dir(path))

		if folder == "internal/client" || folder == "internal/control/httpapi/generated" {
			return nil
		}

		file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)

		if err != nil {
			return err
		}

		found.packages[folder] = append(found.packages[folder], file)
		found.define(folder, file)

		return nil
	})
}

func (found *survey) define(folder string, file *ast.File) {
	for _, declaration := range file.Decls {
		group, ok := declaration.(*ast.GenDecl)

		if !ok || group.Tok != token.CONST {
			continue
		}

		for _, item := range group.Specs {
			spec := item.(*ast.ValueSpec)

			for index, name := range spec.Names {
				if index >= len(spec.Values) {
					continue
				}

				if text, ok := quoted(spec.Values[index]); ok {
					found.constants[folder+"."+name.Name] = text
				}
			}
		}
	}
}

func (found *survey) collect() {
	for folder, files := range found.packages {
		if !strings.HasPrefix(folder, "internal/control") || folder == "internal/control/fault" {
			continue
		}

		for _, file := range files {
			ast.Inspect(file, func(node ast.Node) bool {
				switch part := node.(type) {
				case *ast.CallExpr:
					found.call(folder, file, part)
				case *ast.CompositeLit:
					found.literal(folder, file, part)
				}

				return true
			})
		}
	}

	for _, entry := range found.refusals {
		slices.Sort(entry.messages)
	}
}

func (found *survey) call(folder string, file *ast.File, call *ast.CallExpr) {
	selector, ok := call.Fun.(*ast.SelectorExpr)

	if !ok || named(selector.X) != "fault" {
		return
	}

	count := len(call.Args)

	switch name := selector.Sel.Name; {
	case name == "New" && count == 3:
		found.add(found.text(folder, file, call.Args[1]), number(call.Args[0]), call.Args[2])
	case name == "Conflict" && count == 2:
		found.add(found.text(folder, file, call.Args[0]), http.StatusConflict, call.Args[1])
	case name == "Unprocessable" && count == 2:
		found.add(found.text(folder, file, call.Args[0]), http.StatusUnprocessableEntity, call.Args[1])
	case name == "Unavailable" && count == 3:
		found.add(found.text(folder, file, call.Args[0]), http.StatusServiceUnavailable, call.Args[1])
	case name == "Missing":
		found.add("not_found", http.StatusNotFound, nil)
	case name == "Forbidden":
		found.add("forbidden", http.StatusForbidden, nil)
	case name == "Invalid":
		found.add("invalid_request", http.StatusBadRequest, nil)
	}
}

// literal reads a fault that is written as a value, and the codes that an agent may give for a session.
func (found *survey) literal(folder string, file *ast.File, literal *ast.CompositeLit) {
	_, mapped := literal.Type.(*ast.MapType)

	if mapped && folder == "internal/control/sessions" {
		for _, item := range literal.Elts {
			if pair, ok := item.(*ast.KeyValueExpr); ok && number(pair.Value) != 0 {
				found.add(found.text(folder, file, pair.Key), number(pair.Value), nil)
			}
		}

		return
	}

	selector, ok := literal.Type.(*ast.SelectorExpr)

	if !ok || named(selector.X) != "fault" || selector.Sel.Name != "Error" {
		return
	}

	fields := map[string]ast.Expr{}

	for _, item := range literal.Elts {
		if pair, ok := item.(*ast.KeyValueExpr); ok {
			fields[named(pair.Key)] = pair.Value
		}
	}

	found.add(found.text(folder, file, fields["Code"]), number(fields["Status"]), fields["Message"])
}

func (found *survey) add(code string, status int, message ast.Expr) {
	if code == "" || status == 0 {
		return
	}

	entry := found.refusals[code]

	if entry == nil {
		entry = &refusal{statuses: map[int]bool{}}
		found.refusals[code] = entry
	}

	entry.statuses[status] = true

	text := sentence(message)

	if strings.Trim(text, ellipsis+" .") != "" && !slices.Contains(entry.messages, text) {
		entry.messages = append(entry.messages, text)
	}
}

// text resolves a code, which is a literal or a constant of this or an imported package.
func (found *survey) text(folder string, file *ast.File, value ast.Expr) string {
	if text, ok := quoted(value); ok {
		return text
	}

	switch part := value.(type) {
	case *ast.Ident:
		return found.constants[folder+"."+part.Name]
	case *ast.SelectorExpr:
		for _, item := range file.Imports {
			path, _ := quoted(item.Path)
			local := strings.TrimPrefix(path, "github.com/vontask/runtime/")

			if strings.HasSuffix(path, "/"+named(part.X)) {
				return found.constants[local+"."+part.Sel.Name]
			}
		}
	}

	return ""
}

// keys returns the keys of a map of strings that a package declares.
func (found *survey) keys(folder, name string) ([]string, error) {
	var keys []string

	for _, file := range found.packages[folder] {
		ast.Inspect(file, func(node ast.Node) bool {
			spec, ok := node.(*ast.ValueSpec)

			if !ok || spec.Names[0].Name != name || len(spec.Values) != 1 {
				return true
			}

			literal, ok := spec.Values[0].(*ast.CompositeLit)

			if !ok {
				return true
			}

			for _, item := range literal.Elts {
				if pair, ok := item.(*ast.KeyValueExpr); ok {
					key, _ := quoted(pair.Key)
					keys = append(keys, key)
				}
			}

			return false
		})
	}

	if len(keys) == 0 {
		return nil, fmt.Errorf("the map %s was not found in %s", name, folder)
	}

	return keys, nil
}

func named(value ast.Expr) string {
	if name, ok := value.(*ast.Ident); ok {
		return name.Name
	}

	return ""
}

func quoted(value ast.Expr) (string, bool) {
	literal, ok := value.(*ast.BasicLit)

	if !ok || literal.Kind != token.STRING {
		return "", false
	}

	text, err := strconv.Unquote(literal.Value)

	return text, err == nil
}

// sentence renders a message, with an ellipsis for each part that is known only when the server runs.
func sentence(value ast.Expr) string {
	switch part := value.(type) {
	case nil:
		return ""
	case *ast.BinaryExpr:
		return sentence(part.X) + sentence(part.Y)
	case *ast.CallExpr:
		if selector, ok := part.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Sprintf" {
			return verb.ReplaceAllString(sentence(part.Args[0]), ellipsis)
		}
	}

	if text, ok := quoted(value); ok {
		return text
	}

	return ellipsis
}

// number reads an HTTP status, which is a number or a constant of net/http.
func number(value ast.Expr) int {
	switch part := value.(type) {
	case *ast.BasicLit:
		status, _ := strconv.Atoi(part.Value)

		return status
	case *ast.SelectorExpr:
		return statuses[part.Sel.Name]
	default:
		return 0
	}
}

var statuses = map[string]int{
	"StatusBadRequest":                   http.StatusBadRequest,
	"StatusUnauthorized":                 http.StatusUnauthorized,
	"StatusForbidden":                    http.StatusForbidden,
	"StatusNotFound":                     http.StatusNotFound,
	"StatusMethodNotAllowed":             http.StatusMethodNotAllowed,
	"StatusRequestTimeout":               http.StatusRequestTimeout,
	"StatusConflict":                     http.StatusConflict,
	"StatusGone":                         http.StatusGone,
	"StatusPreconditionFailed":           http.StatusPreconditionFailed,
	"StatusRequestEntityTooLarge":        http.StatusRequestEntityTooLarge,
	"StatusUnsupportedMediaType":         http.StatusUnsupportedMediaType,
	"StatusRequestedRangeNotSatisfiable": http.StatusRequestedRangeNotSatisfiable,
	"StatusUnprocessableEntity":          http.StatusUnprocessableEntity,
	"StatusPreconditionRequired":         http.StatusPreconditionRequired,
	"StatusTooManyRequests":              http.StatusTooManyRequests,
	"StatusInternalServerError":          http.StatusInternalServerError,
	"StatusBadGateway":                   http.StatusBadGateway,
	"StatusServiceUnavailable":           http.StatusServiceUnavailable,
	"StatusGatewayTimeout":               http.StatusGatewayTimeout,
	"StatusInsufficientStorage":          http.StatusInsufficientStorage,
}
