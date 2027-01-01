// Command docgen renders the reference pages whose content has a source in the code: the command line from the cobra
// command definitions, permissions from the roles that the server uses, and error codes from the places that create them.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vontask/runtime/internal/command"
)

const basePath = "/docs/runtime/reference/cli"

func main() {
	output := flag.String("out", "", "directory for the generated Markdown pages")
	manifest := flag.String("manifest", "", "file for the command and flag manifest used by the checks")
	reference := flag.String("reference", "", "directory for the other generated reference pages")
	flag.Parse()

	if *output == "" || *manifest == "" || *reference == "" {
		fmt.Fprintln(os.Stderr, "docgen: -out, -manifest, and -reference are required")
		os.Exit(2)
	}

	root := command.CommandTree()
	if err := os.RemoveAll(*output); err != nil {
		fail(err)
	}

	if err := os.MkdirAll(*output, 0o755); err != nil {
		fail(err)
	}

	pages := &strings.Builder{}
	top := visibleChildren(root)
	writeIndex(pages, root, top)

	for index, child := range top {
		if err := os.WriteFile(filepath.Join(*output, child.Name()+".md"), []byte(renderPage(child, index+1)), 0o644); err != nil {
			fail(err)
		}
	}

	if err := os.WriteFile(filepath.Join(*output, "index.md"), []byte(pages.String()), 0o644); err != nil {
		fail(err)
	}

	if err := writePermissions(*reference); err != nil {
		fail(err)
	}

	if err := writeCodes(*reference); err != nil {
		fail(err)
	}

	tree := manifestOf(root)
	encoded, err := json.MarshalIndent(tree, "", "    ")
	if err != nil {
		fail(err)
	}

	if err := os.MkdirAll(filepath.Dir(*manifest), 0o755); err != nil {
		fail(err)
	}

	if err := os.WriteFile(*manifest, append(encoded, '\n'), 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "docgen:", err)
	os.Exit(1)
}

func visibleChildren(parent *cobra.Command) []*cobra.Command {
	var children []*cobra.Command
	for _, child := range parent.Commands() {
		if child.Hidden || child.Deprecated != "" || child.Name() == "help" || child.Name() == "completion" {
			continue
		}

		children = append(children, child)
	}

	sort.Slice(children, func(left, right int) bool { return children[left].Name() < children[right].Name() })

	return children
}

func pathOf(cmd *cobra.Command) string {
	parts := strings.Fields(cmd.CommandPath())
	if len(parts) > 0 && parts[0] == "runtime" {
		parts = parts[1:]
	}

	return strings.Join(parts, " ")
}

func renderPage(cmd *cobra.Command, order int) string {
	page := &strings.Builder{}
	description := cmd.Short
	if description == "" {
		description = "Reference for the runtime " + cmd.Name() + " command."
	}

	writeFrontmatter(page, "runtime "+cmd.Name(), description, order, cmd.Name())
	fmt.Fprintf(page, "%s\n\n", description)

	if cmd.Long != "" && cmd.Long != cmd.Short {
		fmt.Fprintf(page, "%s\n\n", strings.TrimSpace(cmd.Long))
	}

	writeCommandBody(page, cmd, 1)

	if hasFlags(cmd.InheritedFlags()) {
		fmt.Fprintln(page, "### Global flags")
		fmt.Fprintln(page)
		writeFlags(page, cmd.InheritedFlags())
	}

	writeDescendants(page, cmd)

	return page.String()
}

func writeDescendants(page *strings.Builder, cmd *cobra.Command) {
	for _, child := range visibleChildren(cmd) {
		writeCommand(page, child, 2)
		writeDescendants(page, child)
	}
}

func writeCommand(page *strings.Builder, cmd *cobra.Command, level int) {
	heading := strings.Repeat("#", level)
	fmt.Fprintf(page, "%s %s\n\n", heading, cmd.CommandPath())
	fmt.Fprintf(page, "%s\n\n", cmd.Short)

	writeCommandBody(page, cmd, level)
}

func writeCommandBody(page *strings.Builder, cmd *cobra.Command, level int) {
	subheading := strings.Repeat("#", level+1)
	fmt.Fprintf(page, "%s Usage\n\n", subheading)
	fmt.Fprintf(page, "```text\n%s\n```\n\n", cmd.UseLine())

	children := visibleChildren(cmd)
	own := cmd.NonInheritedFlags()
	inherited := cmd.InheritedFlags()

	if len(children) > 0 {
		fmt.Fprintf(page, "%s Subcommands\n\n", subheading)
		fmt.Fprintln(page, "| Command | Purpose |")
		fmt.Fprintln(page, "| --- | --- |")

		for _, child := range children {
			anchor := anchorOf(child.CommandPath())
			fmt.Fprintf(page, "| [`%s`](#%s) | %s |\n", child.CommandPath(), anchor, tableCell(child.Short))
		}

		fmt.Fprintln(page)
	}

	if hasFlags(own) {
		fmt.Fprintf(page, "%s Flags\n\n", subheading)
		writeFlags(page, own)
	}

	if len(children) > 0 && hasFlags(inherited) {
		fmt.Fprintf(page, "This command also accepts the global flags listed on this page.\n\n")
	}
}

func writeFlags(page *strings.Builder, flags *pflag.FlagSet) {
	fmt.Fprintln(page, "| Option | Type | Default | Description |")
	fmt.Fprintln(page, "| --- | --- | --- | --- |")

	flags.VisitAll(func(flag *pflag.Flag) {
		if flag.Hidden || flag.Deprecated != "" || flag.Name == "help" {
			return
		}

		option := "--" + flag.Name
		if flag.Shorthand != "" {
			option = "-" + flag.Shorthand + ", " + option
		}

		def := flag.DefValue
		if def == "" {
			def = "none"
		} else {
			def = "`" + def + "`"
		}

		fmt.Fprintf(page, "| `%s` | %s | %s | %s |\n", option, flag.Value.Type(), def, tableCell(flag.Usage))
	})

	fmt.Fprintln(page)
}

func hasFlags(flags *pflag.FlagSet) bool {
	found := false
	flags.VisitAll(func(flag *pflag.Flag) {
		if !flag.Hidden && flag.Deprecated == "" && flag.Name != "help" {
			found = true
		}
	})

	return found
}

func writeFrontmatter(page *strings.Builder, title, description string, order int, sidebarLabel string) {
	titleJSON, _ := json.Marshal(title)
	descriptionJSON, _ := json.Marshal(description)
	labelJSON, _ := json.Marshal(sidebarLabel)

	fmt.Fprintln(page, "---")
	fmt.Fprintf(page, "title: %s\n", titleJSON)
	fmt.Fprintf(page, "description: %s\n", descriptionJSON)
	fmt.Fprintln(page, "status: available")
	fmt.Fprintln(page, "sidebar:")
	fmt.Fprintf(page, "    label: %s\n", labelJSON)
	fmt.Fprintf(page, "    order: %d\n", order)
	fmt.Fprintln(page, "tableOfContents:")
	fmt.Fprintln(page, "    minHeadingLevel: 2")
	fmt.Fprintln(page, "    maxHeadingLevel: 2")
	fmt.Fprintln(page, "---")
	fmt.Fprintln(page)
}

func writeIndex(page *strings.Builder, root *cobra.Command, top []*cobra.Command) {
	titleJSON, _ := json.Marshal("Command-line client")
	descriptionJSON, _ := json.Marshal("Commands, flags, and exit codes of the runtime command-line client.")
	labelJSON, _ := json.Marshal("Overview")

	fmt.Fprintln(page, "---")
	fmt.Fprintf(page, "title: %s\n", titleJSON)
	fmt.Fprintf(page, "description: %s\n", descriptionJSON)
	fmt.Fprintln(page, "status: available")
	fmt.Fprintln(page, "sidebar:")
	fmt.Fprintf(page, "    label: %s\n", labelJSON)
	fmt.Fprintln(page, "    order: 0")
	fmt.Fprintln(page, "---")
	fmt.Fprintln(page)

	paragraphs := strings.Split(strings.TrimSpace(root.Long), "\n\n")
	for _, paragraph := range paragraphs {
		if strings.HasPrefix(paragraph, "Exit codes:") {
			fmt.Fprintln(page, "## Exit codes")
			fmt.Fprintln(page)
			fmt.Fprintln(page, "```text")
			fmt.Fprintln(page, strings.TrimSpace(strings.TrimPrefix(paragraph, "Exit codes:")))
			fmt.Fprintln(page, "```")
			fmt.Fprintln(page)

			continue
		}

		fmt.Fprintln(page, strings.Join(strings.Fields(paragraph), " "))
		fmt.Fprintln(page)
	}

	fmt.Fprintln(page, "## Commands")
	fmt.Fprintln(page)
	fmt.Fprintln(page, "| Command | Purpose |")
	fmt.Fprintln(page, "| --- | --- |")
	for _, child := range top {
		fmt.Fprintf(page, "| [`%s`](%s/%s) | %s |\n", child.CommandPath(), basePath, child.Name(), tableCell(child.Short))
	}

	fmt.Fprintln(page)
	fmt.Fprintln(page, "## Global flags")
	fmt.Fprintln(page)
	writeFlags(page, root.PersistentFlags())
}

func tableCell(text string) string {
	collapsed := strings.Join(strings.Fields(text), " ")

	return strings.ReplaceAll(collapsed, "|", "\\|")
}

func anchorOf(commandPath string) string {
	lower := strings.ToLower(commandPath)

	var builder strings.Builder
	for _, char := range lower {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			builder.WriteRune(char)
		case char == ' ' || char == '-':
			builder.WriteRune('-')
		}
	}

	return builder.String()
}

type manifestCommand struct {
	Flags     []manifestFlag `json:"flags"`
	Inherited []manifestFlag `json:"inherited"`
}

type manifestFlag struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	Type      string `json:"type"`
	Default   string `json:"default"`
}

type manifest struct {
	Flags    []manifestFlag              `json:"globalFlags"`
	Commands map[string]*manifestCommand `json:"commands"`
}

func manifestOf(root *cobra.Command) manifest {
	result := manifest{Commands: map[string]*manifestCommand{}}
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		result.Flags = append(result.Flags, flagOf(flag))
	})

	var walk func(parent *cobra.Command)
	walk = func(parent *cobra.Command) {
		for _, child := range visibleChildren(parent) {
			key := pathOf(child)
			entry := &manifestCommand{Flags: []manifestFlag{}, Inherited: []manifestFlag{}}
			child.NonInheritedFlags().VisitAll(func(flag *pflag.Flag) {
				if !flag.Hidden && flag.Name != "help" {
					entry.Flags = append(entry.Flags, flagOf(flag))
				}
			})
			child.InheritedFlags().VisitAll(func(flag *pflag.Flag) {
				if !flag.Hidden && flag.Name != "help" {
					entry.Inherited = append(entry.Inherited, flagOf(flag))
				}
			})
			result.Commands[key] = entry
			walk(child)
		}
	}

	walk(root)

	return result
}

func flagOf(flag *pflag.Flag) manifestFlag {
	return manifestFlag{
		Name:      flag.Name,
		Shorthand: flag.Shorthand,
		Type:      flag.Value.Type(),
		Default:   flag.DefValue,
	}
}
