package files

import (
	"io/fs"
	"os"
	"regexp"
	"runtime"
	"strings"

	"github.com/vontask/runtime/internal/protection"
)

// shortName matches the second name that Windows may give to a file with a long one, such as PRIVAT~1.
var shortName = regexp.MustCompile(`~[0-9]`)

// blocked refuses a path from a request that a rule covers.
func (tree *Tree) blocked(name string) error {
	if tree.disguised(name) {
		return refuse(CodeProtected, "The path %q may be another name of a protected path.", name)
	}

	return tree.covered(name)
}

// covered is blocked for a path whose names were read from the directory itself, so that none is a second name.
func (tree *Tree) covered(name string) error {
	rule, covered := tree.guard.Match(tree.volume, name)

	if !covered {
		return nil
	}

	return tree.refuseRule(name, rule, "is")
}

// overlaps refuses an operation on a folder that could reach a protected path beneath it.
func (tree *Tree) overlaps(name string) error {
	if err := tree.blocked(name); err != nil {
		return err
	}

	rule, covered := tree.guard.Overlaps(tree.volume, name)

	if !covered {
		return nil
	}

	return tree.refuseRule(name, rule, "contains data")
}

func (tree *Tree) refuseRule(name string, rule protection.Rule, verb string) error {
	source := rule.Origin()
	details := map[string]any{"path": name, "source": source}

	if tree.volume != "" {
		details["volume"] = tree.volume
	}

	return &Refusal{
		Code: CodeProtected, Message: "The path \"" + name + "\" " + verb + " protected by " + source + ".", Details: details,
	}
}

// hidden reports whether a listing or search must leave an entry out.
func (tree *Tree) hidden(name string) bool {
	_, covered := tree.guard.Match(tree.volume, name)

	return covered
}

// disguised reports whether Windows could resolve the path to an entry with another name: a short name, or a stream of
// a file. Rules are compared with names, so such a path is refused wherever rules apply.
func (tree *Tree) disguised(name string) bool {
	return runtime.GOOS == "windows" && !tree.guard.Empty() && (shortName.MatchString(name) || strings.Contains(name, ":"))
}

// checkLink uses the open handle. An alias can point anywhere under a protected directory, even in another volume.
func (tree *Tree) checkLink(file *os.File, info fs.FileInfo) error {
	if !tree.guard.Empty() && linked(file, info) {
		return refuse(CodeProtected, "A file with several names may be a protected one.")
	}

	return nil
}
