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
)

// ranks lists the cumulative roles from least to most capable with the permissions each one adds.
var ranks = []struct {
	role string

	adds []Permission
}{
	{"viewer", []Permission{ConfigRead, ReleaseRead, InstanceRead, OperationRead, AgentRead, SecretRead}},
	{"developer", []Permission{ConfigWrite, ConfigPublish, ReleaseCreate, ProposalReview}},
	{"operator", []Permission{DeploymentCreate, TargetWrite, InstanceControl, SecretWrite}},
	{"admin", []Permission{
		SecretReveal, AccessManage, TokenManage, WorkspaceManage, EnvironmentManage,
		AgentManage, ScopeManage, AuditRead, PolicyManage, GovernanceOverride,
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

// Permissions returns everything a role allows. An unknown role allows nothing.
func Permissions(role string) []Permission {
	return slices.Clone(roles[role])
}

// Roles returns the roles that include a permission, for use with Clause.
func Roles(permission Permission) []string {
	holders := []string{}

	for role, allowed := range roles {
		if slices.Contains(allowed, permission) {
			holders = append(holders, role)
		}
	}

	slices.Sort(holders)

	return holders
}
