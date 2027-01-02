package command

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var policies = view[client.Policy]{
	titles: []string{"ID", "KIND", "SCOPE ID", "ENVIRONMENT ID", "INSTANCE ID", "VOLUME", "PATH", "VERSION", "SETTINGS"},
	row: func(item client.Policy) []string {
		return []string{
			item.ID.String(), string(item.Kind), item.ScopeID.String(), optional(item.EnvironmentID),
			optional(item.InstanceID), optional(item.Volume), optional(item.Path), number(item.Version),
			summarise(item.Settings),
		}
	},
	name: func(item client.Policy) string { return item.ID.String() },
}

var policyVersions = view[client.PolicyVersion]{
	titles: []string{"VERSION", "AT", "AUTHOR", "DELETED", "SETTINGS"},
	row: func(item client.PolicyVersion) []string {
		return []string{
			number(item.Version), moment(item.CreatedAt), item.Author.Name, strconv.FormatBool(item.Deleted),
			summarise(item.Settings),
		}
	},
	name: func(item client.PolicyVersion) string { return number(item.Version) },
}

var policySources = view[client.EffectivePolicy]{
	titles: []string{"APPLIES", "REPLACED", "COMBINED"},
	row: func(item client.EffectivePolicy) []string {
		var applied, replaced []string

		for _, source := range item.Sources {
			policy := source.Policy

			line := policy.ID.String() + " (" + string(source.Reason) + ") " + summarise(policy.Settings)

			if source.Applies {
				applied = append(applied, line)
			} else {
				replaced = append(replaced, line)
			}
		}

		combined := ""

		if item.Loop != nil {
			combined = summariseLoop(*item.Loop)
		} else if item.Detection != nil {
			combined = summariseDetection(*item.Detection)
		}

		return []string{strings.Join(applied, "; "), strings.Join(replaced, "; "), combined}
	},
	name: func(item client.EffectivePolicy) string {
		var applied []string

		for _, source := range item.Sources {
			if source.Applies {
				applied = append(applied, source.Policy.ID.String())
			}
		}

		return strings.Join(applied, "\n")
	},
}

func summarise(settings client.PolicySettings) string {
	if settings.Loop != nil || settings.Detection != nil {
		var text string

		if settings.Loop != nil {
			text = summariseLoop(*settings.Loop)
		} else {
			text = summariseDetection(*settings.Detection)
		}

		if settings.Mandatory {
			text += ", mandatory"
		}

		return text
	}

	parts := []string{number(settings.Approvals) + " approvals"}

	if settings.Mandatory {
		parts = append(parts, "mandatory")
	}

	if settings.SeparateAuthors {
		parts = append(parts, "not by authors")
	}

	if settings.SeparatePublisher {
		parts = append(parts, "approver may not publish")
	}

	if settings.Reviewers != nil {
		parts = append(parts, number(len(*settings.Reviewers))+" named reviewers")
	}

	return strings.Join(parts, ", ")
}

// demand holds the settings flags of a policy.
type demand struct {
	reviewers []string

	approvals int

	mandatory, authors, publisher bool

	loop reaction

	detection recognition
}

func (choice *demand) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.IntVar(&choice.approvals, "approvals", 1, "how many different people must approve")
	flags.BoolVar(&choice.mandatory, "mandatory", false, "keep the requirement for every more specific place")
	flags.BoolVar(&choice.authors, "separate-authors", true, "ignore approvals from authors and the submitter")
	flags.BoolVar(&choice.publisher, "separate-publisher", false, "stop approvers from publishing the change")
	flags.StringSliceVar(
		&choice.reviewers, "reviewer", nil, "count only approvals from this member, repeatable, empty for anyone",
	)

	choice.loop.bind(cmd)
	choice.detection.bind(cmd)
}

// amend replaces the settings whose flags were given.
func (cli *console) amend(
	ctx context.Context,
	cmd *cobra.Command,
	space uuid.UUID,
	settings *client.PolicySettings,
	choice *demand,
) error {
	if approvals := changed(cmd, "approvals", &choice.approvals); approvals != nil {
		settings.Approvals = *approvals
	}

	if mandatory := changed(cmd, "mandatory", &choice.mandatory); mandatory != nil {
		settings.Mandatory = *mandatory
	}

	if authors := changed(cmd, "separate-authors", &choice.authors); authors != nil {
		settings.SeparateAuthors = *authors
	}

	if publisher := changed(cmd, "separate-publisher", &choice.publisher); publisher != nil {
		settings.SeparatePublisher = *publisher
	}

	live := client.LoopSettings{}

	if settings.Loop != nil {
		live = *settings.Loop
	}

	if err := choice.loop.amend(cli, cmd, &live); err != nil {
		return err
	}

	// Settings of the wrong kind are sent as they are, so that the server names the mistake.
	if settings.Loop != nil || live != (client.LoopSettings{}) {
		settings.Loop = &live
	}

	detected := client.DetectionSettings{}

	if settings.Detection != nil {
		detected = *settings.Detection
	}

	if err := choice.detection.amend(cli, cmd, &detected); err != nil {
		return err
	}

	if settings.Detection != nil || detected != (client.DetectionSettings{}) {
		settings.Detection = &detected
	}

	if !cmd.Flags().Changed("reviewer") {
		return nil
	}

	settings.Reviewers = nil

	named := []uuid.UUID{}

	for _, reference := range choice.reviewers {
		if reference == "" {
			continue
		}

		found, err := cli.member(ctx, space, reference)

		if err != nil {
			return err
		}

		named = append(named, found)
	}

	if len(named) != 0 {
		settings.Reviewers = &named
	}

	return nil
}

func (cli *console) policies() *cobra.Command {
	list, get, versions := cli.policyReads()

	remove := removal("delete <policy-id>", "Delete a policy.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeletePolicy(ctx, space, found)
		})

	return group("policy", "Manage policies for approval, live changes, and detection of credentials.",
		list, get, versions, cli.policyCreate(), cli.policyUpdate(), remove, cli.policyExplain())
}

// located resolves the workspace and an ID argument.
func (cli *console) located(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
	found, err := identifier(reference)

	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}

	api, space, err := cli.scoped(ctx)

	return api, space, found, err
}

// chosen reads an optional ID.
func chosen(reference string) (*uuid.UUID, error) {
	if reference == "" {
		return nil, nil
	}

	found, err := identifier(reference)

	return &found, err
}

func (cli *console) policyReads() (*cobra.Command, *cobra.Command, *cobra.Command) {
	var scope, kind string

	list := listed(cli, "list", "List policies.", 0, policies, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		holder, _, err := cli.filters(ctx, space, scope, "")

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListPoliciesParams{Limit: limit, Cursor: cursor, ScopeID: holder}

			if kind != "" {
				params.Kind = new(client.PolicyKind(kind))
			}

			return api.ListPolicies(ctx, space, params)
		}, nil
	})

	list.Flags().StringVar(&scope, "scope", "", "only policies held at exactly this application, group, or workspace")
	list.Flags().StringVar(&kind, "kind", "", kindText)

	get := shown(cli, "get <policy-id>", "Show a policy.", 1, policies,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetPolicy(ctx, space, found)
		})

	versions := listed(cli, "versions <policy-id>", "List every version of a policy.", 1, policyVersions,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListPolicyVersionsParams{Limit: limit, Cursor: cursor}

				return api.ListPolicyVersions(ctx, space, found, params)
			}, nil
		})

	return list, get, versions
}

func (cli *console) policyCreate() *cobra.Command {
	var kind, scope, env, instance, path, volume, note string
	var choice demand
	var cmd *cobra.Command

	cmd = shown(cli, "create", "Require approval for a kind of change, or set a rule for live changes or credentials.", 0, policies,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			if kind == "" || scope == "" {
				return nil, usage("--kind and --scope are required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			holder, stage, err := cli.filters(ctx, space, scope, env)

			if err != nil {
				return nil, err
			}

			target, err := chosen(instance)

			if err != nil {
				return nil, err
			}

			body := client.PolicyCreate{
				Kind:          client.PolicyKind(kind),
				ScopeID:       *holder,
				EnvironmentID: stage,
				InstanceID:    target,
				Path:          changed(cmd, "path", &path),
				Volume:        changed(cmd, "volume", &volume),
				Note:          changed(cmd, "note", &note),
				Settings:      client.PolicySettings{Approvals: choice.approvals, SeparateAuthors: choice.authors},
			}

			switch body.Kind {
			case client.PolicyLoop:
				body.Settings = client.PolicySettings{Loop: &client.LoopSettings{}}
			case client.PolicyDetection:
				body.Settings = client.PolicySettings{Detection: &client.DetectionSettings{}}
			case client.PolicyProtected:
				body.Settings = client.PolicySettings{Mandatory: true}
			}

			if err := cli.amend(ctx, cmd, space, &body.Settings, &choice); err != nil {
				return nil, err
			}

			return api.CreatePolicy(ctx, space, body)
		})

	cmd.Flags().StringVar(&kind, "kind", "", kindText)
	cmd.Flags().StringVar(&scope, "scope", "", "application, group, or workspace the policy covers, \".\" for the whole workspace")
	cmd.Flags().StringVar(&env, "env", "", "limit the policy to one environment")
	cmd.Flags().StringVar(&instance, "instance", "", "limit a live change or protected policy to one instance by ID")
	cmd.Flags().StringVar(&path, "path", "", "path pattern such as plugins/**, or a protected path such as config/*.yml")
	cmd.Flags().StringVar(&volume, "volume", "", "volume of a protected path, empty for the live directory only")
	cmd.Flags().StringVar(&note, "note", "", "why a path is protected")

	choice.bind(cmd)

	cmd.Example = "  runtime policy create --kind publication --scope bukkit --env production --approvals 2\n" +
		"  runtime policy create --kind loop --scope bukkit --mode proposal --drift restore --path 'plugins/**'\n" +
		"  runtime policy create --kind protected --scope bukkit --path 'config/*.yml' --note 'Holds database passwords'"

	return cmd
}

func (cli *console) policyUpdate() *cobra.Command {
	var choice demand
	var cmd *cobra.Command

	cmd = shown(cli, "update <policy-id>", "Replace the settings whose flags are given.", 1, policies,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			current, err := fetch[client.Policy](api.GetPolicy(ctx, space, found))

			if err != nil {
				return nil, err
			}

			body := client.PolicyUpdate{Version: current.value.Version, Settings: current.value.Settings}

			if err := cli.amend(ctx, cmd, space, &body.Settings, &choice); err != nil {
				return nil, err
			}

			return api.UpdatePolicy(ctx, space, found, body)
		})

	choice.bind(cmd)

	return cmd
}

func (cli *console) policyExplain() *cobra.Command {
	var kind, env, instance, path string
	var cmd *cobra.Command

	cmd = shown(cli, "explain <scope>", "Show which policies apply to a place, and why.", 1, policySources,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			scope, stage, err := cli.filters(ctx, space, arguments[0], env)

			if err != nil {
				return nil, err
			}

			if scope == nil {
				return nil, usage("Name an application, group, or workspace, or \".\" for the whole workspace.")
			}

			target, err := chosen(instance)

			if err != nil {
				return nil, err
			}

			return api.GetEffectivePolicy(ctx, space, &client.GetEffectivePolicyParams{
				Kind: client.PolicyKind(kind), ScopeID: *scope, EnvironmentID: stage, InstanceID: target,
				Path: changed(cmd, "path", &path),
			})
		})

	cmd.Flags().StringVar(&kind, "kind", "publication", kindText)
	cmd.Flags().StringVar(&env, "env", "", "environment (default a change that covers every environment)")
	cmd.Flags().StringVar(&instance, "instance", "", "instance ID, for live change policies")
	cmd.Flags().StringVar(&path, "path", "", "file path, variable name, or workload")

	return cmd
}
