package patch

import (
	"strings"
	"testing"
)

func TestScalarsAreBoundedInTheirSource(t *testing.T) {
	cases := map[string]struct {
		format  Format
		content string

		// want lists each path and the source between its bounds. A question mark stands for a value without any.
		want []string
	}{
		"yaml": {
			FormatYAML,
			"# ü\na: plain text # note\nb: 'it''s'\nc: \"x\\\"y\"\nd: 12\ne: [ä, 'z']\nf:\n  - g: true\n" +
				"h: !!str tagged\n",
			[]string{"a=plain text", "b=it''s", "c=x\\\"y", "d=12", "e.0=ä", "e.1=z", "f.0.g=true", "h=tagged"},
		},
		"yaml anchors": {
			FormatYAML, "a: &x one\nb: *x\nc: &y \"two\"\n", []string{"a=one", "c=two"},
		},
		"yaml blocks": {
			FormatYAML,
			"a: |\n  one\n\n  two\nb: >-\n    three\n    four\nc: last\n",
			[]string{"a=one\n\n  two", "b=three\n    four", "c=last"},
		},
		"yaml values that depend on layout": {
			FormatYAML, "a: one\n  two\nb:\nc: \"one\n  two\"\n", []string{"a=?", "b=?", "c=one\n  two"},
		},
		"yaml with carriage returns and a mark": {
			FormatYAML, "\ufeffa: one\r\nb:\r\n  c: 'two'\r\n", []string{"a=one", "b.c=two"},
		},
		"json": {
			FormatJSON,
			"{\n  \"a\": \"x\\u0041\", \"b\" : [1, null,\n true, \"\"],\"c\":{\"d\":-2.50}}",
			[]string{"a=x\\u0041", "b.0=1", "b.1=null", "b.2=true", "b.3=", "c.d=-2.50"},
		},
		"toml": {
			FormatTOML,
			"a = 'x'\n[b]\nc.d = \"y\" # note\ne = [1, \"z\"]\nf = {g = 2020-01-01}\nh = \"\"\"\none\ntwo\"\"\"\n" +
				"[[i]]\nj = ''\n",
			[]string{"a=x", "b.c.d=y", "b.e.0=1", "b.e.1=z", "b.f.g=2020-01-01", "b.h=one\ntwo", "i.0.j="},
		},
		"properties": {
			FormatProperties, "a=one two\n! note\nb : x\\\n  y\nc\n", []string{"a=one two", "b=x\\\n  y", "c="},
		},
	}

	for name, example := range cases {
		t.Run(name, func(t *testing.T) {
			scalars, err := ListScalars(example.format, []byte(example.content))

			if err != nil {
				t.Fatal(err)
			}

			var found []string

			for _, scalar := range scalars {
				text := "?"

				if scalar.Start >= 0 {
					text = example.content[scalar.Start:scalar.End]
				}

				found = append(found, strings.Join(scalar.Path, ".")+"="+text)
			}

			if strings.Join(found, "|") != strings.Join(example.want, "|") {
				t.Fatalf("found %q, want %q", found, example.want)
			}
		})
	}
}
