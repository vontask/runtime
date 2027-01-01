package template

import (
	"errors"
	"testing"
)

func TestParseAcceptsAndChecksProtectedPaths(t *testing.T) {
	for _, content := range []string{
		`{"protected":[{"path":"secret"}]}`,
		`{"protected":[{"volume":"worlds","path":"level.dat"},{"path":"config/*.yml"}]}`,
	} {
		if _, err := Parse([]byte(content)); err != nil {
			t.Errorf("Parse(%s) = %v", content, err)
		}
	}

	for _, content := range []string{
		`{"protected":[{"path":"../secret"}]}`,
		`{"protected":[{"volume":"Bad Name","path":"x"}]}`,
		`{"protected":[{"path":"a/**"}]}`,
		`{"protected":[{"path":"a"}],"unknown":1}`,
	} {
		if _, err := Parse([]byte(content)); !errors.Is(err, ErrInvalid) {
			t.Errorf("Parse(%s) = %v, want ErrInvalid", content, err)
		}
	}
}
