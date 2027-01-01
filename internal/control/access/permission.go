// Package access decides what a principal may do. Every domain authorises through it.
package access

import (
	"slices"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Permission names one kind of action. Code checks permissions and never roles.
type Permission = generated.Permission

const (
	ConfigRead         = generated.PermissionConfigRead
	ConfigWrite        = generated.PermissionConfigWrite
	ConfigPublish      = generated.PermissionConfigPublish
	ReleaseRead        = generated.PermissionReleaseRead
	ReleaseCreate      = generated.PermissionReleaseCreate
	InstanceRead       = generated.PermissionInstanceRead
	InstanceControl    = generated.PermissionInstanceControl
	OperationRead      = generated.PermissionOperationRead
	AgentRead          = generated.PermissionAgentRead
	AgentManage        = generated.PermissionAgentManage
	SecretRead         = generated.PermissionSecretRead
	SecretUse          = generated.PermissionSecretUse
	SecretDeclassify   = generated.PermissionSecretDeclassify
	SecretWrite        = generated.PermissionSecretWrite
	SecretReveal       = generated.PermissionSecretReveal
	DeploymentCreate   = generated.PermissionDeploymentCreate
	TargetWrite        = generated.PermissionTargetWrite
	AccessManage       = generated.PermissionAccessManage
	TokenManage        = generated.PermissionTokenManage
	WorkspaceManage    = generated.PermissionWorkspaceManage
	EnvironmentManage  = generated.PermissionEnvironmentManage
	ScopeManage        = generated.PermissionScopeManage
	AuditRead          = generated.PermissionAuditRead
	ProposalReview     = generated.PermissionProposalReview
	PolicyManage       = generated.PermissionPolicyManage
	GovernanceOverride = generated.PermissionGovernanceOverride

	// ConfigEnforce covers entries that are mandatory or become so.
	ConfigEnforce = generated.PermissionConfigEnforce

	ConsoleRead    = generated.PermissionConsoleRead
	ConsoleWrite   = generated.PermissionConsoleWrite
	FileRead       = generated.PermissionFileRead
	FileWrite      = generated.PermissionFileWrite
	BackupRead     = generated.PermissionBackupRead
	BackupCreate   = generated.PermissionBackupCreate
	BackupRestore  = generated.PermissionBackupRestore
	BackupDelete   = generated.PermissionBackupDelete
	ScheduleManage = generated.PermissionScheduleManage

	DatastoreUse     = generated.PermissionDatastoreUse
	DatastoreReveal  = generated.PermissionDatastoreReveal
	DatastoreCreate  = generated.PermissionDatastoreCreate
	DatastoreDestroy = generated.PermissionDatastoreDestroy

	// GroupManage covers what a group includes, which never changes settings.
	GroupManage = generated.PermissionGroupManage
)

// RoleCustom is the role of a grant whose permissions come from a role the workspace defined.
const RoleCustom = string(generated.Custom)

// ranks lists the cumulative roles from least to most capable with the permissions each one adds.
var ranks = []struct {
	role string

	adds []Permission
}{
	{"viewer", []Permission{ConfigRead, ReleaseRead, InstanceRead, OperationRead, AgentRead, SecretRead, SecretUse}},
	{"developer", []Permission{ConfigWrite, ConfigPublish, ReleaseCreate, ProposalReview, ConfigEnforce, DatastoreUse}},
	{"operator", []Permission{
		DeploymentCreate, TargetWrite, InstanceControl, SecretWrite, ConsoleRead, ConsoleWrite, FileRead, FileWrite,
		BackupRead, BackupCreate, BackupRestore, BackupDelete, ScheduleManage, GroupManage,
	}},
	{"admin", []Permission{
		SecretReveal, SecretDeclassify, AccessManage, TokenManage, WorkspaceManage, EnvironmentManage,
		AgentManage, ScopeManage, AuditRead, PolicyManage, GovernanceOverride,
		DatastoreReveal, DatastoreCreate, DatastoreDestroy,
	}},
}

// roles maps every role to everything it allows. The auditor stands outside the ranks.
var roles = func() map[string][]Permission {
	index := map[string][]Permission{"auditor": {ConfigRead, AuditRead}}

	var allowed []Permission

	for _, rank := range ranks {
		allowed = append(allowed, rank.adds...)

		index[rank.role] = slices.Clone(allowed)
	}

	return index
}()

// Builtin lists the built-in roles, starting with the least capable.
func Builtin() []string {
	names := make([]string, 0, len(roles))

	for _, rank := range ranks {
		names = append(names, rank.role)
	}

	return append(names, "auditor")
}

// Permissions returns everything a built-in role allows. A custom or unknown role allows nothing here.
func Permissions(role string) []Permission {
	return slices.Clone(roles[role])
}

// Expand returns the permissions that a grant's authority stands for. Each element is a built-in role or a permission.
func Expand(authority []string) []Permission {
	var held []Permission

	for _, element := range authority {
		if included, builtin := roles[element]; builtin {
			held = append(held, included...)
		} else {
			held = append(held, Permission(element))
		}
	}

	slices.Sort(held)

	return slices.Compact(held)
}

// shareable lists the permissions that concern a single instance. Only these take effect on what a group merely
// includes. Everything else reaches the whole application or environment.
var shareable = []Permission{
	InstanceRead, InstanceControl, OperationRead, ConsoleRead, ConsoleWrite, FileRead, FileWrite, BackupRead,
	BackupCreate, BackupRestore,
}

// Shareable returns the permissions of a grant's authority that take effect on an included instance.
func Shareable(authority []string) []Permission {
	return slices.DeleteFunc(Expand(authority), func(permission Permission) bool {
		return !Shared(permission)
	})
}

// Shared reports whether a permission takes effect on an included instance.
func Shared(permission Permission) bool {
	return slices.Contains(shareable, permission)
}

// Roles returns the authority that allows a permission: the built-in roles that include it, and the permission itself
// for custom roles. Compare it with grants.authority using the && operator, as Clause does.
func Roles(permission Permission) []string {
	holders := []string{string(permission)}

	for role, allowed := range roles {
		if slices.Contains(allowed, permission) {
			holders = append(holders, role)
		}
	}

	slices.Sort(holders)

	return holders
}
