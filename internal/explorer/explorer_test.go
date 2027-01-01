package explorer_test

import (
	"encoding/json"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/vontask/runtime/api"
	"github.com/vontask/runtime/internal/explorer"
)

const (
	server = "https://runtime.example.com/api/v1/"
	id     = "00000000-0000-4000-8000-000000000001"
)

type object = map[string]any

func load(t *testing.T) *explorer.Catalogue {
	t.Helper()

	catalogue, err := explorer.Load()

	if err != nil {
		t.Fatal(err)
	}

	return catalogue
}

func find(t *testing.T, name string) *explorer.Operation {
	t.Helper()

	operation, err := load(t).Find(name)

	if err != nil {
		t.Fatal(err)
	}

	return operation
}

// suspicious matches names that usually belong to something a generic client must neither see nor send.
var suspicious = regexp.MustCompile(`(?i)secret|token|password|passphrase|credential|recovery|private|cookie|passkey|` +
	`(access|application|client|signing|api)key|^(value|uri|key|codes)$`)

// harmless lists the properties with such a name that hold no secret, each with the reason.
var harmless = map[string]string{
	"BackupImport.key":                      "the name of an object in storage",
	"Change.credentials":                    "findings without values",
	"ChangePut.credentials":                 "decisions without values",
	"ConversionItem.secret":                 "a reference",
	"ConvertedVariable.secret":              "a reference",
	"CredentialFinding.key":                 "the name of a field",
	"CredentialExtraction.secretId":         "an ID",
	"DatastoreOutput.secret":                "whether it is one",
	"DatastoreOutput.value":                 "present only for outputs that are no secret",
	"DatastoreOutputPut.secret":             "whether it is one",
	"DestinationStorage.accessKeyId":        "the public half of a key pair",
	"DestinationUpdate.accessKeyId":         "the public half of a key pair",
	"ExtensionActivationSettings.secretSet": "whether each secret is stored, without values",
	"ExtensionApproval.value":               "a permission, host, event pattern, schedule or storage amount, never a secret",
	"ExtensionThemeDefinition.tokens":       "theme design tokens, not credentials",
	"DetectionRule.key":                     "the name of a field",
	"FileSearchSkips.secret":                "a number of files",
	"IdentityProvider.clientSecretSet":      "whether there is one",
	"InstanceMetric.value":                  "a measurement",
	"InstanceServerUuid.value":              "an identifier, not a credential",
	"LoopCredential.key":                    "the name of a field",
	"LoopCredential.secret":                 "a reference",
	"LoopCredentialItem.key":                "the name of a field",
	"LoopCredentialItem.secretId":           "an ID",
	"LoopCredentialSecret.secretId":         "an ID",
	"LoopCredentialVerdict.key":             "the name of a field",
	"LoopFinding.key":                       "the name of a field",
	"LoopSettings.credentials":              "what Loop does with findings",
	"LoopVolatile.key":                      "the name of a field",
	"LoopWithheldPart.key":                  "the name of a field",
	"ManifestVariable.secret":               "a reference",
	"MasterKeyUsage.credentials":            "a count",
	"MasterKeyUsage.secretVersions":         "a count",
	"MasterKeyUsage.signInSecrets":          "a count",
	"MetricPoint.value":                     "a measurement",
	"Mirror.credential":                     "its kind and public half",
	"MirrorCreate.credential":               "an object whose secret parts are marked",
	"MirrorUpdate.credential":               "an object whose secret parts are marked",
	"MonitoringMeasure.value":               "a measurement",
	"PanelConnection.hasApplicationKey":     "whether there is one",
	"PanelConnection.hasClientKey":          "whether there is one",
	"PatchOperation.value":                  "configuration, which Runtime examines for credentials",
	"SensitiveFinding.key":                  "the name of a field",
	"SignInMethods.password":                "whether the installation has this method",
	"Template.credentials":                  "findings without values",
	"TemplateApply.credentials":             "decisions without values",
	"TemplateConversion.credentials":        "findings without values",
	"TemplateCreate.credentials":            "decisions without values",
	"TemplateImport.credentials":            "decisions without values",
	"TemplateVersion.credentials":           "findings without values",
	"TemplateVersionCreate.credentials":     "decisions without values",
	"UserAccount.password":                  "whether the account has one",
	"VariableSource.secret":                 "a reference",
	"Webhook.previousSecretExpiresAt":       "a time",
}

// doubts collects the suspicious properties of a schema that nothing marks.
func doubts(name string, reference *openapi3.SchemaRef, seen map[*openapi3.Schema]bool, report func(string)) {
	if reference == nil || reference.Value == nil || seen[reference.Value] {
		return
	}

	schema := reference.Value
	seen[schema] = true

	if reference.Ref != "" {
		name = path.Base(reference.Ref)
	}

	if schema.Extensions["x-secret"] == true {
		return
	}

	for key, property := range schema.Properties {
		if suspicious.MatchString(key) && property.Value.Extensions["x-secret"] != true {
			report(name + "." + key)
		}

		doubts(name, property, seen, report)
	}

	for _, part := range slices.Concat(schema.AllOf, schema.OneOf, schema.AnyOf) {
		doubts(name, part, seen, report)
	}

	doubts(name, schema.Items, seen, report)
	doubts(name, schema.AdditionalProperties.Schema, seen, report)
}

// A new endpoint whose response or request seems to hold a secret fails here until somebody marks it or says why not.
func TestEverySecretIsMarkedInTheContract(t *testing.T) {
	document, err := openapi3.NewLoader().LoadFromData(api.Document)

	if err != nil {
		t.Fatal(err)
	}

	used := map[string]bool{}

	for route, item := range document.Paths.Map() {
		for _, source := range item.Operations() {
			if source.Extensions["x-secret"] == true || source.Extensions["x-manual"] != nil {
				continue
			}

			report := func(property string) {
				used[property] = true

				if harmless[property] == "" {
					t.Errorf("%s (%s) has %s. Mark the property or the operation with x-secret, or explain in this test "+
						"why it is harmless.", source.OperationID, route, property)
				}
			}

			seen := map[*openapi3.Schema]bool{}

			for status, response := range source.Responses.Map() {
				if !strings.HasPrefix(status, "2") {
					continue
				}

				for _, media := range response.Value.Content {
					doubts("response of "+source.OperationID, media.Schema, seen, report)
				}
			}

			if source.RequestBody != nil {
				for _, media := range source.RequestBody.Value.Content {
					doubts("request of "+source.OperationID, media.Schema, seen, report)
				}
			}
		}
	}

	for property := range harmless {
		if !used[property] {
			t.Errorf("%s is explained here but no callable operation has it", property)
		}
	}
}

func TestMarksAreKnown(t *testing.T) {
	document, err := openapi3.NewLoader().LoadFromData(api.Document)

	if err != nil {
		t.Fatal(err)
	}

	account := regexp.MustCompile(`^/(me/|sessions|sign-ins|setup|account-resets|identity-providers|users/)`)

	for route, item := range document.Paths.Map() {
		for method, source := range item.Operations() {
			manual := source.Extensions["x-manual"]

			if manual != nil && !slices.Contains([]any{"sign-in", "person", "transfer"}, manual) {
				t.Errorf("%s has the unknown mark %v", source.OperationID, manual)
			}

			for _, mark := range []string{"x-secret", "x-read-only"} {
				if value := source.Extensions[mark]; value != nil && value != true {
					t.Errorf("%s has %s: %v", source.OperationID, mark, value)
				}
			}

			if account.MatchString(route) && method != "GET" && manual != "sign-in" {
				t.Errorf("%s concerns an account or signing in and needs x-manual: sign-in", source.OperationID)
			}
		}
	}
}

func TestOperationsThatAGenericClientLeavesAlone(t *testing.T) {
	for reason, names := range map[string][]string{
		"reveal or issue a secret": {
			"revealVersion", "revealDatastoreOutput", "createToken", "createEnrolment", "createWebhook",
			"rotateWebhookSecret", "createTransferAddresses", "readFile", "copyFile",
		},
		"signs in": {
			"createSession", "completeSetup", "createAccountReset", "replaceRecoveryCodes", "createSecondFactor",
			"confirmSecondFactor", "changePassword", "createSshKey", "createIdentityProvider", "finishProviderSignIn",
		},
		"needs a secret value": {
			"createSecret", "createVersion", "putDatastoreOutput", "rotateDatastoreOutput", "putRegistry",
			"createPanelConnection",
		},
		"stream or a file": {
			"streamEvents", "streamConsole", "streamInstanceUsage", "exportAudits", "getContract", "downloadFile",
			"readEntry", "readTransfer",
		},
		"content of a file":     {"uploadFile", "writeUpload", "writeTransfer"},
		"moving a file":         {"createUpload", "beginFileTransfer"},
		"judgement of a person": {"overrideProposal", "restartAudits", "restartInstallationAudits", "activateMasterKey"},
	} {
		for _, name := range names {
			if obstacle := find(t, name).Obstacle(); !strings.Contains(obstacle, reason) {
				t.Errorf("%s: %q does not say %q", name, obstacle, reason)
			}
		}
	}

	for _, name := range []string{
		"listSecrets", "createEnvironment", "createHold", "createDestination", "createMember", "createGrant", "searchFiles",
		"updateWebhook", "listInstallationAudits", "putChange",
	} {
		if obstacle := find(t, name).Obstacle(); obstacle != "" {
			t.Errorf("%s is refused: %s", name, obstacle)
		}
	}
}

func TestOnlyMarkedRequestsCountAsReading(t *testing.T) {
	var marked []string

	for _, operation := range load(t).All() {
		if operation.Method != "GET" && !operation.Changes() {
			marked = append(marked, operation.Name)
		}
	}

	slices.Sort(marked)

	expected := []string{
		"previewAccessBulk", "previewBackupPolicy", "previewBulkOperation", "previewGroupContents",
		"previewUpdate", "previewVariableConversion", "scanMirrorHost", "testMirror",
	}

	if !slices.Equal(marked, expected) {
		t.Fatalf("reading requests: %v", marked)
	}
}

func TestSearchFindsOperationsByTheirWords(t *testing.T) {
	for query, name := range map[string]string{
		"release hold": "releaseHold", "create environment": "createEnvironment", "/audit/health": "getAuditHealth",
		"listRetainedData": "listRetainedData",
	} {
		found := load(t).Search(query, "")

		if len(found) == 0 || found[0].Name != name {
			t.Errorf("%q does not begin with %s", query, name)
		}
	}

	for _, operation := range load(t).Search("", "quotas") {
		if !slices.Contains(operation.Tags, "quotas") {
			t.Errorf("%s has another tag", operation.Name)
		}
	}

	if found := load(t).Search("xylophone", ""); len(found) != 0 {
		t.Errorf("nonsense found %d operations", len(found))
	}
}

func TestDescriptionsStayWithinTheirLimit(t *testing.T) {
	for _, operation := range load(t).All() {
		content, err := json.Marshal(operation.Describe(48 << 10))

		if err != nil || len(content) > 48<<10 {
			t.Errorf("%s: %d bytes, %v", operation.Name, len(content), err)
		}
	}

	described := find(t, "createHold").Describe(48 << 10)
	content, _ := json.Marshal(described)

	for _, part := range []string{`"auditAction":"hold.applied"`, `"reason":{`, `"required":["reason"]`, `"201"`} {
		if !strings.Contains(string(content), part) {
			t.Errorf("the description lacks %s: %s", part, content)
		}
	}

	if _, err := load(t).Component("HoldCreate", 48<<10); err != nil {
		t.Error(err)
	}
}

func prepare(t *testing.T, name string, parameters object, body string) (string, string, error) {
	t.Helper()

	arguments := explorer.Arguments{Parameters: parameters}

	if body != "" {
		decoder := json.NewDecoder(strings.NewReader(body))
		decoder.UseNumber()

		if err := decoder.Decode(&arguments.Body); err != nil {
			t.Fatal(err)
		}
	}

	request, err := find(t, name).Prepare(t.Context(), server, arguments)

	if err != nil {
		return "", "", err
	}

	content, err := io.ReadAll(request.Body)

	if err != nil {
		t.Fatal(err)
	}

	if single := explorer.Single(request.Context()); single != find(t, name).Changes() {
		t.Errorf("%s: sent once = %v", name, single)
	}

	return request.URL.String(), string(content), nil
}

func TestRequestsAreBuiltFromTheContract(t *testing.T) {
	space := server + "workspaces/" + id

	for _, test := range []struct {
		name       string
		parameters object
		body       string
		address    string
	}{
		{"listHolds", object{"workspaceId": id, "active": "true", "limit": json.Number("5")}, "",
			space + "/holds?active=true&limit=5"},
		{"listTransfers", object{"workspaceId": id, "state": []any{"running", "failed"}}, "",
			space + "/transfers?state=running&state=failed"},
		{"deleteRegistry", object{"workspaceId": id, "host": "../../audit?x=1#y%2e"}, "",
			space + "/registries/..%2F..%2Faudit%3Fx=1%23y%252e"},
		{"createHold", object{"workspaceId": id}, `{"scopeId":"` + id + `","reason":"maintenance"}`, space + "/holds"},
	} {
		address, body, err := prepare(t, test.name, test.parameters, test.body)

		if err != nil || address != test.address {
			t.Errorf("%s: %s, %v", test.name, address, err)
		}

		if test.body != "" && !strings.Contains(body, "maintenance") {
			t.Errorf("%s lost its body: %q", test.name, body)
		}
	}
}

func TestWrongArgumentsAreExplained(t *testing.T) {
	const planted = "planted-credential-4410"

	scoped := func(more object) object {
		found := object{"workspaceId": id}
		maps.Copy(found, more)

		return found
	}

	for _, test := range []struct {
		name       string
		parameters object
		body       string
		expected   string
	}{
		{"listHolds", object{}, "", "workspaceId is required"},
		{"listHolds", object{"workspaceId": "main"}, "", "must have the format uuid"},
		{"listHolds", scoped(object{"url": "https://example.com"}), "", `"url" does not exist`},
		{"listHolds", scoped(object{"Authorization": "x"}), "", `"Authorization" does not exist`},
		{"listHolds", scoped(object{"limit": "many"}), "", "must be of the type integer"},
		{"listHolds", scoped(object{"limit": json.Number("5000")}), "", "limit: number must be at most 200"},
		{"listHolds", scoped(nil), `{}`, "takes no body"},
		{"deleteRegistry", scoped(object{"host": ".."}), "", "must name something"},
		{"deleteRegistry", scoped(object{"host": "a\r\nX: y"}), "", "control character"},
		{"createHold", scoped(nil), "", "A body is required"},
		{"createHold", scoped(nil), `{"scopeId":"` + id + `"}`, `property "reason" is missing`},
		{"createHold", scoped(nil), `{"reason":"x","until":"y"}`, `has no property "until"`},
		{"createHold", scoped(nil), `{"reason":"x","expiresAt":"tomorrow"}`, "body.expiresAt must have the format date-time"},
		{"createHold", scoped(nil), `{"reason":5}`, "body.reason"},
		{"createMember", scoped(nil), `{"email":"a@example.com","password":"` + planted + `"}`, "takes a secret"},
		{"createDestination", scoped(nil), `{"name":"a","url":"https://example.com","credential":"` + planted + `"}`,
			"takes a secret"},
		{"searchFiles", scoped(object{"instanceId": id, "content": planted}), "", "is refused here"},
		{"decideChangeCredentials", scoped(object{"draftId": id, "changeId": id}), `{"all":"allow"}`, "only when a person"},
		{"decideLoopCredentials", scoped(nil), `{"action":"publish","reason":"x","items":[{"changeId":"` + id +
			`","digest":"d","key":["a"],"decision":"rotate"}]}`, "body.items[0].decision"},
		{"revealVersion", scoped(object{"secretId": id, "version": json.Number("1")}), "", "cannot be called"},
	} {
		_, _, err := prepare(t, test.name, test.parameters, test.body)

		if err == nil || !strings.Contains(err.Error(), test.expected) {
			t.Errorf("%s %v %s: %v", test.name, test.parameters, test.body, err)
		}

		if err != nil && strings.Contains(err.Error(), planted) {
			t.Errorf("%s repeats a value: %v", test.name, err)
		}
	}
}
