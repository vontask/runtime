package patch

import (
	"encoding/json"
	"math/rand/v2"
	"testing"
)

func TestAmendPatch(t *testing.T) {
	const inherited = "motd: hi\nport: 1\nlimits:\n  cpu: 1\n  memory: 2\nservers:\n  - id: a\n    port: 1\n  - id: b\n    port: 2\n" +
		"plugins: [x, y]\n"

	// Each edit starts from what the existing operations lead to.
	tests := []struct {
		name      string
		inherited string
		existing  string
		edit      string
		want      string
	}{
		{
			"one key", inherited, ``, `{"op":"set","path":["port"],"value":5}`,
			`{"op":"set","path":["port"],"value":5}`,
		},
		{
			"unrelated operations stay, also a redundant one", inherited,
			`{"op":"set","path":["motd"],"value":"hi"},{"op":"set","path":["port"],"value":7,"expect":1}`,
			`{"op":"set","path":["port"],"value":5}`,
			`{"op":"set","path":["motd"],"value":"hi"},{"op":"set","path":["port"],"value":5,"expect":1}`,
		},
		{
			"restored value inherits again", inherited, `{"op":"set","path":["port"],"value":7}`,
			`{"op":"set","path":["port"],"value":1}`, ``,
		},
		{
			"restored removal inherits again", inherited, `{"op":"remove","path":["port"]}`,
			`{"op":"set","path":["port"],"value":1}`, ``,
		},
		{
			"deleted key", inherited, ``, `{"op":"remove","path":["port"]}`, `{"op":"remove","path":["port"]}`,
		},
		{
			"null is a value", inherited, `{"op":"remove","path":["port"]}`,
			`{"op":"set","path":["port"],"value":null}`, `{"op":"set","path":["port"],"value":null}`,
		},
		{
			"deleted key that only the patch had", inherited, `{"op":"set","path":["extra"],"value":1}`,
			`{"op":"remove","path":["extra"]}`, ``,
		},
		{
			"empty mapping is a value", inherited, `{"op":"set","path":["extra","a"],"value":1}`,
			`{"op":"remove","path":["extra","a"]}`, `{"op":"set","path":["extra"],"value":{}}`,
		},
		{
			"emptied mapping", inherited, ``, `{"op":"set","path":["limits"],"value":{}}`,
			`{"op":"remove","path":["limits","cpu"]},{"op":"remove","path":["limits","memory"]}`,
		},
		{
			"empty list", inherited, ``, `{"op":"set","path":["plugins"],"value":[]}`,
			`{"op":"set","path":["plugins"],"value":[]}`,
		},
		{
			"operation on a parent", inherited, `{"op":"set","path":["limits"],"value":{"cpu":4,"disk":1}}`,
			`{"op":"set","path":["limits","cpu"],"value":8}`,
			`{"op":"set","path":["limits"],"value":{"cpu":8,"disk":1}}`,
		},
		{
			"operation on a parent becomes redundant", inherited,
			`{"op":"set","path":["limits"],"value":{"cpu":4,"memory":2}}`,
			`{"op":"set","path":["limits","cpu"],"value":1}`, ``,
		},
		{
			"mapping replaced by a scalar", inherited, `{"op":"set","path":["limits","cpu"],"value":3}`,
			`{"op":"set","path":["limits"],"value":"none"}`, `{"op":"set","path":["limits"],"value":"none"}`,
		},
		{
			"removed mapping returns with one other key", inherited, `{"op":"remove","path":["limits"]}`,
			`{"op":"set","path":["limits"],"value":{"cpu":1,"memory":9}}`,
			`{"op":"set","path":["limits","memory"],"value":9}`,
		},
		{
			"list item by identity", inherited, ``,
			`{"op":"set","path":["servers",{"match":{"id":"b"}},"port"],"value":9}`,
			`{"op":"set","path":["servers",{"match":{"id":"b"}},"port"],"value":9}`,
		},
		{
			"list item with another matcher restored", inherited,
			`{"op":"set","path":["servers",{"match":{"port":2}},"tag"],"value":"x"},` +
				`{"op":"set","path":["servers",{"match":{"id":"a"}},"port"],"value":1}`,
			`{"op":"remove","path":["servers",{"match":{"id":"b"}},"tag"]}`,
			`{"op":"set","path":["servers",{"match":{"id":"a"}},"port"],"value":1}`,
		},
		{
			"added and removed list items", inherited, ``,
			`{"op":"remove","path":["servers",{"match":{"id":"a"}}]},{"op":"append","path":["servers"],"value":{"id":"c"}}`,
			`{"op":"remove","path":["servers",{"match":{"id":"a"}}]},{"op":"append","path":["servers"],"value":{"id":"c"}}`,
		},
		{
			"appended item changes in place", inherited, `{"op":"append","path":["servers"],"value":{"id":"c","port":3}}`,
			`{"op":"set","path":["servers",{"match":{"id":"c"}},"port"],"value":4}`,
			`{"op":"append","path":["servers"],"value":{"id":"c","port":4}}`,
		},
		{
			"appended item removed", inherited, `{"op":"append","path":["servers"],"value":{"id":"c"}}`,
			`{"op":"remove","path":["servers",{"match":{"id":"c"}}]}`, ``,
		},
		{
			"added value", inherited, `{"op":"append","path":["plugins"],"value":"z"}`,
			`{"op":"append","path":["plugins"],"value":"w"}`,
			`{"op":"append","path":["plugins"],"value":"z"},{"op":"append","path":["plugins"],"value":"w"}`,
		},
		{
			"own value removed", inherited,
			`{"op":"append","path":["plugins"],"value":"z"},{"op":"append","path":["plugins"],"value":"w"}`,
			`{"op":"set","path":["plugins"],"value":["x","y","w"]}`, `{"op":"append","path":["plugins"],"value":"w"}`,
		},
		{
			"inherited value removed", inherited, ``, `{"op":"set","path":["plugins"],"value":["y"]}`,
			`{"op":"set","path":["plugins"],"value":["y"]}`,
		},
		{
			"whole list extended", inherited, `{"op":"set","path":["plugins"],"value":["a"]}`,
			`{"op":"append","path":["plugins"],"value":"b"}`, `{"op":"set","path":["plugins"],"value":["a","b"]}`,
		},
		{
			"reordered items", inherited, ``,
			`{"op":"set","path":["servers"],"value":[{"id":"b","port":2},{"id":"a","port":1}]}`,
			`{"op":"set","path":["servers"],"value":[{"id":"b","port":2},{"id":"a","port":1}]}`,
		},
		{
			"secret reference in a sibling", "token: ${SECRET}\nport: 1\n", ``, `{"op":"set","path":["port"],"value":2}`,
			`{"op":"set","path":["port"],"value":2}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			existing := mustPatch(t, test.existing)
			before, err := ApplyPatch(FormatYAML, []byte(test.inherited), existing)

			if err != nil {
				t.Fatal(err)
			}

			after, err := ApplyPatch(FormatYAML, before, mustPatch(t, test.edit))

			if err != nil {
				t.Fatal(err)
			}

			amended, err := AmendPatch(FormatYAML, []byte(test.inherited), existing, before, after)

			if err != nil {
				t.Fatal(err)
			}

			got, _ := json.Marshal(amended)
			want, _ := json.Marshal(mustPatch(t, test.want))

			if string(got) != string(want) {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}

func TestAmendPatchRefuses(t *testing.T) {
	const anchored = "base: &base {a: 1}\nuse:\n  <<: *base\n  b: 2\nfree: 1\n"

	_, err := AmendPatch(
		FormatYAML, []byte(anchored), Patch{}, []byte(anchored),
		[]byte("base: &base {a: 1}\nuse:\n  <<: *base\n  b: 3\nfree: 1\n"),
	)

	if codeOf(err) != CodeDocument {
		t.Errorf("anchored edit: %v", err)
	}

	amended, err := AmendPatch(
		FormatYAML, []byte(anchored), Patch{}, []byte(anchored),
		[]byte("base: &base {a: 1}\nuse:\n  <<: *base\n  b: 2\nfree: 2\n"),
	)

	if err != nil || len(amended.Operations) != 1 {
		t.Errorf("edit beside the anchor: %v, %v", amended, err)
	}

	// The document holds another value than the patch leads to, so a layer above decides it.
	_, err = AmendPatch(FormatYAML, []byte("a: 1\n"), Patch{}, []byte("a: 2\n"), []byte("a: 3\n"))

	if codeOf(err) != CodeConflict {
		t.Errorf("overridden key: %v", err)
	}
}

func TestSelectDecided(t *testing.T) {
	existing := mustPatch(t, `{"op":"set","path":["a","b"],"value":1}`)
	before := []byte("a:\n  b: 1\n  c: 1\nd: 1\n")

	selected, err := SelectDecided(FormatYAML, existing, before, []byte("a:\n  b: 2\n  c: 2\nd: 2\n"))

	if err != nil || string(selected) != "a:\n  b: 2\n  c: 1\nd: 1\n" {
		t.Errorf("got %q, %v", selected, err)
	}
}

func TestSettleDocuments(t *testing.T) {
	base := []byte("a: 1\nb: 1\nitems:\n  - id: x\n    v: 1\n    w: 1\n  - id: y\n    v: 1\n")
	left := []byte("a: 2\nb: 1\nitems:\n  - id: x\n    v: 2\n    w: 1\n  - id: y\n    v: 1\n")
	right := []byte("a: 3\nb: 3\nitems:\n  - id: x\n    v: 3\n    w: 3\n  - id: y\n    v: 1\n")

	for winner, want := range map[Side]string{
		SideLeft:  "a: 2\nb: 3\nitems:\n  - id: x\n    v: 2\n    w: 3\n  - id: y\n    v: 1\n",
		SideRight: "a: 3\nb: 3\nitems:\n  - id: x\n    v: 3\n    w: 3\n  - id: y\n    v: 1\n",
	} {
		content, conflicts, err := SettleDocuments(FormatYAML, base, left, right, winner)

		if err != nil || string(content) != want {
			t.Errorf("got %q, %v", content, err)
		}

		if len(conflicts) != 2 || conflicts[0].String() != "a" || conflicts[1].String() != "items[id].v" {
			t.Errorf("conflicts %v", conflicts)
		}
	}
}

// An amended patch always leads to the edited document, and an edit that is undone leaves nothing of itself behind.
func TestAmendedPatchReproducesRandomEdits(t *testing.T) {
	for _, format := range []Format{FormatYAML, FormatJSON, FormatTOML, FormatProperties} {
		random := rand.New(rand.NewPCG(7, 11))

		for range 400 {
			root := randomValue(random, format, 0)

			for root.kind != kindMapping {
				root = randomValue(random, format, 0)
			}

			owned := mutateValue(random, format, root, 0)
			edited := mutateValue(random, format, owned, 0)
			inherited := renderValue(t, random, format, root)
			before := renderValue(t, random, format, owned)
			after := renderValue(t, random, format, edited)
			existing, err := DerivePatch(format, inherited, before)

			if err != nil {
				continue
			}

			amended, err := AmendPatch(format, inherited, existing, before, after)

			if err != nil {
				if _, underivable := DerivePatch(format, inherited, after); underivable == nil {
					t.Fatalf("%s: %v\ninherited %s\nbefore %s\nafter %s", format, err, inherited, before, after)
				}

				continue
			}

			restored, err := AmendPatch(format, inherited, amended, after, inherited)

			if err != nil || len(restored.Operations) != 0 {
				t.Fatalf("%s: restored %v, %v\ninherited %s\nafter %s", format, restored, err, inherited, after)
			}
		}
	}
}
