package files

// blocked refuses a path that a protection rule covers, naming the path and the rule's source without quoting any
// file content.
func (tree *Tree) blocked(name string) error {
	rule, covered := tree.guard.Match(tree.volume, name)

	if !covered {
		return nil
	}

	source := sourceOf(rule.Source)

	return &Refusal{
		Code: CodeProtected, Message: "The path \"" + name + "\" is protected by " + source + ".",
		Details: protectedDetails(name, tree.volume, source),
	}
}

// overlaps refuses an operation on a folder that could reach a protected path beneath it.
func (tree *Tree) overlaps(name string) error {
	rule, covered := tree.guard.Overlaps(tree.volume, name)

	if !covered {
		return nil
	}

	source := sourceOf(rule.Source)

	return &Refusal{
		Code: CodeProtected, Message: "The path \"" + name + "\" contains data protected by " + source + ".",
		Details: protectedDetails(name, tree.volume, source),
	}
}

func protectedDetails(name string, volume string, source string) map[string]any {
	details := map[string]any{"path": name, "source": source}

	if volume != "" {
		details["volume"] = volume
	}

	return details
}

// hidden reports whether a listing or search must leave an entry out. The agent only receives rules when the caller
// is not exempt, so an exempt caller sees every entry.
func (tree *Tree) hidden(name string) bool {
	_, covered := tree.guard.Match(tree.volume, name)

	return covered
}

func sourceOf(source string) string {
	if source == "" {
		return "a protection rule"
	}

	return source
}
