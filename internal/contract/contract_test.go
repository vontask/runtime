package contract_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/api"
	"github.com/vontask/runtime/internal/contract"
)

const sample = `openapi: 3.0.3
info: {title: Sample, version: "1"}
servers: [{url: /api/v1}]
security: [{bearer: []}, {session: []}]
paths:
  /things/{thingId}:
    parameters:
      - {name: thingId, in: path, required: true, schema: {type: string, format: uuid}}
    get:
      operationId: getThing
      summary: Read a thing.
      parameters:
        - {name: limit, in: query, schema: {type: integer, maximum: 200}}
      responses:
        '200': {description: A thing, content: {application/json: {schema: {$ref: '#/components/schemas/Thing'}}}}
        default: {$ref: '#/components/responses/Error'}
    put:
      operationId: putThing
      x-audit: thing.updated
      requestBody:
        content: {application/json: {schema: {$ref: '#/components/schemas/ThingPut'}}}
      responses:
        '200': {description: A thing, content: {application/json: {schema: {$ref: '#/components/schemas/Thing'}}}}
        default: {$ref: '#/components/responses/Error'}
components:
  securitySchemes:
    bearer: {type: http, scheme: bearer}
    session: {type: apiKey, in: cookie, name: session}
  responses:
    Error: {description: A failure, content: {application/json: {schema: {type: object}}}}
  schemas:
    Kind: {type: string, enum: [large, small]}
    Thing:
      type: object
      x-bounded: At most 10 parts.
      required: [id, description]
      properties:
        id: {type: string, format: uuid}
        description: {type: string}
        kind: {$ref: '#/components/schemas/Kind'}
        parts: {type: array, items: {$ref: '#/components/schemas/Thing'}}
    ThingPut:
      type: object
      required: [description]
      properties:
        description: {type: string, maxLength: 100}
        kind: {$ref: '#/components/schemas/Kind'}
        size: {type: integer, minimum: 1, nullable: true}
`

func compare(test *testing.T, before, after string) []string {
	test.Helper()

	baseline, err := contract.Compact([]byte(before))

	if err != nil {
		test.Fatal(err)
	}

	old, err := contract.Load(baseline)

	if err != nil {
		test.Fatal(err)
	}

	now, err := contract.Load([]byte(after))

	if err != nil {
		test.Fatal(err)
	}

	return contract.Compare(old, now)
}

func TestCompareNamesBreakingChanges(test *testing.T) {
	const get, put = "GET /things/{}", "PUT /things/{}"

	cases := []struct{ name, old, now, change string }{
		{"address", "/api/v1", "/api/v2", "servers: address changed from /api/v1 to /api/v2"},
		{"path", "/things/{thingId}", "/items/{thingId}", get + ": operation removed"},
		{"operation ID", "getThing", "readThing", get + ": operation ID changed from getThing to readThing"},
		{"authentication", "[{bearer: []}, {session: []}]", "[{session: []}]", get + ": authentication by bearer removed"},
		{"parameter", "name: limit", "name: size", get + ": query limit parameter removed"},
		{"required parameter", "{name: limit, in: query", "{name: limit, required: true, in: query",
			get + ": query limit parameter became required"},
		{"parameter limit", "maximum: 200", "maximum: 100", get + " query limit parameter: maximum lowered to 100"},
		{"path parameter", "{type: string, format: uuid}}\n    get", "{type: integer}}\n    get",
			get + " path 1 parameter: type changed from string to integer"},
		{"body", "requestBody:\n", "requestBody:\n        required: true\n", put + ": request body became required"},
		{"property removed", "        parts: {type: array, items: {$ref: '#/components/schemas/Thing'}}\n", "",
			"schema Thing in responses: property parts removed"},
		{"property optional", "required: [id, description]", "required: [id]",
			"schema Thing in responses: property description became optional"},
		{"response type", "id: {type: string, format: uuid}", "id: {type: integer}",
			"schema Thing in responses property id: type changed from string to integer"},
		{"response null", "description: {type: string}", "description: {type: string, nullable: true}",
			"schema Thing in responses property description: null became possible"},
		{"request property", "        size: {type: integer, minimum: 1, nullable: true}\n", "",
			"schema ThingPut in requests: property size removed"},
		{"required property", "required: [description]\n", "required: [description, size]\n",
			"schema ThingPut in requests: property size became required"},
		{"request null", ", nullable: true", "", "schema ThingPut in requests property size: null is no longer accepted"},
		{"request length", "maxLength: 100", "maxLength: 50",
			"schema ThingPut in requests property description: maxLength lowered to 50"},
		{"request pattern", "maxLength: 100", "maxLength: 100, pattern: '^a'",
			"schema ThingPut in requests property description: pattern changed to ^a"},
		{"request value", "[large, small]", "[large]", "schema Kind in requests: value small removed"},
		{"success", "'200': {description: A thing", "'203': {description: A thing", get + ": response 200 removed"},
	}

	for _, example := range cases {
		test.Run(example.name, func(test *testing.T) {
			if !strings.Contains(sample, example.old) {
				test.Fatal("the example changes nothing")
			}

			changes := compare(test, sample, strings.ReplaceAll(sample, example.old, example.now))

			if !slices.Contains(changes, example.change) {
				test.Errorf("got %q", changes)
			}
		})
	}
}

func TestCompareAcceptsCompatibleChanges(test *testing.T) {
	cases := []struct{ name, old, now string }{
		{"wording", "Read a thing.", "Return a thing."},
		{"path parameter name", "thingId", "id"},
		{"optional parameter", "parameters:\n        - {",
			"parameters:\n        - {name: new, in: query, schema: {type: string}}\n        - {"},
		{"new value", "[large, small]", "[large, medium, small]"},
		{"new properties", "        kind:", "        fresh: {type: boolean}\n        kind:"},
		{"wider request", "maxLength: 100", "maxLength: 200"},
		{"public operation", "operationId: getThing", "operationId: getThing\n      security: []"},
		{"new operation", "    put:",
			"    delete: {operationId: removeThing, responses: {'204': {description: Gone}}}\n    put:"},
	}

	for _, example := range cases {
		test.Run(example.name, func(test *testing.T) {
			if !strings.Contains(sample, example.old) {
				test.Fatal("the example changes nothing")
			}

			if changes := compare(test, sample, strings.ReplaceAll(sample, example.old, example.now)); len(changes) > 0 {
				test.Errorf("got %q", changes)
			}
		})
	}
}

func TestBaselineKeepsPropertiesNamedLikeKeywords(test *testing.T) {
	baseline, err := contract.Compact([]byte(sample))

	if err != nil {
		test.Fatal(err)
	}

	if bytes.Contains(baseline, []byte("Read a thing")) || bytes.Contains(baseline, []byte("x-")) {
		test.Errorf("remarks were kept: %s", baseline)
	}

	if !bytes.Contains(baseline, []byte(`"description":{"type":"string"}`)) {
		test.Errorf("a property was lost: %s", baseline)
	}
}

func TestVerifyNeedsExactAcknowledgements(test *testing.T) {
	baseline, err := contract.Compact([]byte(sample))

	if err != nil {
		test.Fatal(err)
	}

	broken := []byte(strings.Replace(sample, "maxLength: 100", "maxLength: 50", 1))

	const entry = "changes:\n  - change: 'schema ThingPut in requests property description: maxLength lowered to 50'\n"

	cases := []struct {
		name, file, problem string
		current             []byte
	}{
		{"nothing changed", string(contract.Blank()), "", []byte(sample)},
		{"acknowledged", entry + "    reason: Longer texts never worked.\n", "", broken},
		{"not acknowledged", "changes: []\n", "not acknowledged: schema ThingPut", broken},
		{"without a reason", entry, "needs both", broken},
		{"unknown field", entry + "    because: x\n", "because", broken},
		{"no longer true", entry + "    reason: Longer texts never worked.\n", "acknowledged but not found", []byte(sample)},
	}

	for _, example := range cases {
		test.Run(example.name, func(test *testing.T) {
			err := contract.Verify(baseline, example.current, []byte(example.file))

			if example.problem == "" && err != nil {
				test.Error(err)
			}

			if example.problem != "" && (err == nil || !strings.Contains(err.Error(), example.problem)) {
				test.Errorf("got %v", err)
			}
		})
	}
}

func TestReviewFindsUndocumentedAnswers(test *testing.T) {
	cases := []struct{ name, old, now, problem string }{
		{"list without a bound", "      x-bounded: At most 10 parts.\n", "", "does not state what bounds it"},
		{"missing error", "        default: {$ref: '#/components/responses/Error'}\n", "", "is not the structured error"},
	}

	for _, example := range cases {
		test.Run(example.name, func(test *testing.T) {
			document, err := contract.Load([]byte(strings.ReplaceAll(sample, example.old, example.now)))

			if err != nil {
				test.Fatal(err)
			}

			problems := contract.Review(document)

			if len(problems) != 2 || !strings.Contains(problems[0], example.problem) {
				test.Errorf("got %q", problems)
			}
		})
	}
}

func TestContractDocumentsErrorsAndLists(test *testing.T) {
	document, err := contract.Load(api.Document)

	if err != nil {
		test.Fatal(err)
	}

	for _, problem := range contract.Review(document) {
		test.Error(problem)
	}
}
