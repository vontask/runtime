package resolve

import "testing"

func TestEscapedContentIsRestored(t *testing.T) {
	for _, content := range []string{
		"", "plain $5 $$", "a: ${name}", "$${name}", "$$${name}", "${", "${HOME} ${a.b}${c}", "$${ ${",
	} {
		escaped := Escape([]byte(content))

		if found := Scan(escaped); len(found) != 0 {
			t.Errorf("%q still refers to %v", content, found)
		}

		if restored, err := Substitute(escaped, nil); err != nil || string(restored) != content {
			t.Errorf("%q became %q: %v", content, restored, err)
		}
	}
}
