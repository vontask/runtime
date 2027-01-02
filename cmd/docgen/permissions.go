package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/control/access"
)

// purposes explains each permission. A permission without an entry fails the build, so that none goes undocumented.
var purposes = []struct {
	permission access.Permission
	text       string
}{
	{access.ConfigRead, "Read configuration, drafts, revisions, policies, and templates"},
	{access.ConfigWrite, "Edit drafts, upload assets, and manage templates"},
	{access.ConfigPublish, "Publish drafts"},
	{access.ConfigEnforce, "Add, change, or remove mandatory configuration, besides the ordinary permission"},
	{access.ReleaseRead, "Read releases"},
	{access.ReleaseCreate, "Create releases"},
	{access.DeploymentCreate, "Deploy, roll back, and start or cancel a deployment"},
	{access.TargetWrite, "Change the number of instances, what they run with, and their machine selection"},
	{access.InstanceRead, "Read instances, their crashes, and their use of resources"},
	{access.InstanceControl, "Start, stop, restart, and reinstall instances, and delete the data they left"},
	{access.OperationRead, "Read deployments and operations"},
	{access.ConsoleRead, "Read console output"},
	{access.ConsoleWrite, "Send commands to a console"},
	{access.FileRead, "List, read, and download live files"},
	{access.FileWrite, "Change live files. Files that a release owns need `config.write` as well"},
	{access.SecretRead, "See names, versions, and uses of secrets, but never a value"},
	{access.SecretUse, "Refer to a secret in configuration and publish the reference"},
	{access.SecretWrite, "Create secrets and add versions"},
	{access.SecretReveal, "Show the value of a secret, and read files that contain one"},
	{access.SecretDeclassify, "Allow protected content in ordinary configuration, and lift the protection of a path"},
	{access.ProposalReview, "Approve and reject change requests and waiting deployments"},
	{access.PolicyManage, "Manage policies, webhooks, retention, and audit destinations"},
	{access.GovernanceOverride, "Carry out one change without the approvals it lacks"},
	{access.AuditRead, "Read and export the audit log, and read webhooks"},
	{access.AccessManage, "Manage members, roles, and access"},
	{access.TokenManage, "Manage API tokens"},
	{access.ScopeManage, "Create, rename, move, archive, and delete groups and applications"},
	{access.GroupManage, "Create groups and change what they include"},
	{access.EnvironmentManage, "Create, rename, and archive environments"},
	{access.AgentRead, "Read machines and their capacity"},
	{access.AgentManage, "Add, rename, and revoke machines, and pause or resume new instances on them"},
	{access.WorkspaceManage, "Rename the workspace, and manage its panel connections and import profiles"},
	{access.BackupRead, "Read backups, restores, and backup policies"},
	{access.BackupCreate, "Back up instances and import backups"},
	{access.BackupRestore, "Restore backups"},
	{access.BackupDelete, "Delete and protect backups, and hand imported ones over"},
	{access.ScheduleManage, "Manage and run workflows, and manage backup policies and their schedules"},
	{access.DatastoreUse, "Read databases, and bind them to configuration"},
	{access.DatastoreCreate, "Register and change databases, and set or rotate their outputs"},
	{access.DatastoreReveal, "Show the value of a database output"},
	{access.DatastoreDestroy, "Archive and remove databases, and retire their credentials"},
}

// writePermissions renders the built-in roles from the table that authorises requests.
func writePermissions(directory string) error {
	page := &strings.Builder{}
	builtin := access.Builtin()
	known := map[access.Permission]bool{}

	writePageHeader(
		page, "Permissions", "Every permission, what it allows, and which built-in roles include it.", 40,
	)

	fmt.Fprintln(page, "A role is a set of permissions, and access gives a person or token a role on an "+
		"application, group, or workspace. "+
		"[Permissions and group access](/docs/runtime/security/permissions) explains how they combine. This table "+
		"comes from the definitions that the server uses to authorise requests.")
	fmt.Fprintln(page)
	fmt.Fprintf(page, "| Permission | Allows | %s |\n", strings.Join(builtin, " | "))
	fmt.Fprintf(page, "| --- | --- |%s\n", strings.Repeat(" --- |", len(builtin)))

	for _, purpose := range purposes {
		known[purpose.permission] = true

		fmt.Fprintf(page, "| `%s` | %s |", purpose.permission, purpose.text)

		for _, role := range builtin {
			mark := "No"
			if slices.Contains(access.Permissions(role), purpose.permission) {
				mark = "Yes"
			}

			fmt.Fprintf(page, " %s |", mark)
		}

		fmt.Fprintln(page)
	}

	for _, role := range builtin {
		for _, permission := range access.Permissions(role) {
			if !known[permission] {
				return fmt.Errorf("permission %s has no description in cmd/docgen/permissions.go", permission)
			}
		}
	}

	fmt.Fprintln(page)
	fmt.Fprintln(page, "## On instances a group also contains")
	fmt.Fprintln(page)
	fmt.Fprintln(page, "Access on a single instance, or on a group that also contains an instance without being where "+
		"it lives, conveys only the permissions that concern an instance:")
	fmt.Fprintln(page)

	for _, permission := range access.Shareable(builtin) {
		fmt.Fprintf(page, "- `%s`\n", permission)
	}

	return os.WriteFile(filepath.Join(directory, "permissions.md"), []byte(page.String()), 0o644)
}

func writePageHeader(page *strings.Builder, title, description string, order int) {
	fmt.Fprintf(page, "---\ntitle: %s\ndescription: %s\nstatus: available\nsidebar:\n    order: %d\n---\n\n",
		title, description, order)
}
