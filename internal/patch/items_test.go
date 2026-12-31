package patch

import (
	"encoding/json"
	"math/rand/v2"
	"testing"
)

func TestDocumentDerivesSingleItems(t *testing.T) {
	for name, test := range map[string][3]string{
		"append scalars":      {`[1,2]`, `[1,2,3,4]`, `[{"op":"append","path":["l"],"value":3},{"op":"append","path":["l"],"value":4}]`},
		"repeated scalar":     {`[1,2]`, `[1,2,1]`, `[{"op":"set","path":["l"],"value":[1,2,1],"expect":[1,2]}]`},
		"insert":              {`[1,2]`, `[1,3,2]`, `[{"op":"set","path":["l"],"value":[1,3,2],"expect":[1,2]}]`},
		"remove":              {`[1,2]`, `[1]`, `[{"op":"set","path":["l"],"value":[1],"expect":[1,2]}]`},
		"into an empty list":  {`[]`, `[null]`, `[{"op":"append","path":["l"],"value":null}]`},
		"change an item":      {`[{"id":1,"a":1},{"id":2,"a":1}]`, `[{"id":1,"a":1},{"id":2,"a":null}]`, `[{"op":"set","path":["l",{"match":{"id":2}},"a"],"value":null,"expect":1}]`},
		"remove an item":      {`[{"key":"x"},{"key":"y"}]`, `[{"key":"y"}]`, `[{"op":"remove","path":["l",{"match":{"key":"x"}}],"expect":{"key":"x"}}]`},
		"identity not unique": {`[{"id":1,"name":"x"},{"id":1,"name":"y"}]`, `[{"id":1,"name":"x"},{"id":1,"name":"y","a":1}]`, `[{"op":"set","path":["l",{"match":{"name":"y"}},"a"],"value":1,"expectAbsent":true}]`},
		"no identity":         {`[{"a":1},{"a":2}]`, `[{"a":1},{"a":3}]`, `[{"op":"set","path":["l"],"value":[{"a":1},{"a":3}],"expect":[{"a":1},{"a":2}]}]`},
		"order of items":      {`[{"id":1},{"id":2}]`, `[{"id":2},{"id":1}]`, `[{"op":"set","path":["l"],"value":[{"id":2},{"id":1}],"expect":[{"id":1},{"id":2}]}]`},
		"nested":              {`[{"id":1,"l":["a"]}]`, `[{"id":1,"l":["a","b"]}]`, `[{"op":"append","path":["l",{"match":{"id":1}},"l"],"value":"b"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			before, after := []byte(`{"l":`+test[0]+`}`), []byte(`{"l":`+test[1]+`}`)
			source, err := ReadDocument(FormatJSON, before)
			if err != nil {
				t.Fatal(err)
			}
			target, err := ReadDocument(FormatJSON, after)
			if err != nil {
				t.Fatal(err)
			}
			patch, err := source.Derive(target)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(patch.Operations)
			if err != nil || string(encoded) != test[2] {
				t.Fatalf("%s %v", encoded, err)
			}
			result, err := ApplyPatch(FormatJSON, before, patch)
			if err != nil {
				t.Fatal(err)
			}
			if written, err := ReadDocument(FormatJSON, result); err != nil || !written.Equals(target) {
				t.Fatalf("%s %v", result, err)
			}

			// Other callers still replace the whole list.
			whole, err := DerivePatch(FormatJSON, before, after)
			if err != nil || len(whole.Operations) != 1 || len(whole.Operations[0].Path) != 1 || whole.Operations[0].Action != ActionSet {
				t.Fatalf("%+v %v", whole, err)
			}
		})
	}
}

func TestSingleItemsReproduceRandomDocuments(t *testing.T) {
	narrow := 0
	for seed := range uint64(8000) {
		random := rand.New(rand.NewPCG(seed, 5))
		list := func() *node {
			value := &node{kind: kindList}
			for range random.IntN(5) {
				item := newMapping()
				item.assign("id", newNumber(numbers[random.IntN(5)]))
				item.assign("v", randomValue(random, FormatJSON, 3))
				value.items = append(value.items, item)
			}

			return value
		}
		source := newMapping()
		source.assign("l", list())
		target := mutateValue(random, FormatJSON, source, 0)
		if random.IntN(3) == 0 {
			target = newMapping()
			target.assign("l", list())
		}
		patch, err := deriveNodes(source, target, true)
		if err != nil {
			t.Fatal(err)
		}
		commands, err := compilePatch(patch)
		if err != nil {
			t.Fatal(err)
		}
		result := source.clone()
		for _, command := range commands {
			if len(command.steps) > 1 || command.action == ActionAppend {
				narrow++
			}
			if result, err = applyCommand(result, command); err != nil {
				t.Fatal(err)
			}
		}
		if !equalNodes(result, target) {
			t.Fatalf("seed %d: %s became %s instead of %s", seed, readRaw(source), readRaw(result), readRaw(target))
		}
	}
	if narrow < 1000 {
		t.Fatalf("only %d narrow operations", narrow)
	}
}
