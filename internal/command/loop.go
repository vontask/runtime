package command

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

const kindText = "publication, deployment, administration, loop, detection, or protected"

// reaction holds the flags that set how Loop handles live changes.
type reaction struct {
	file string

	mode, drift, follow, destination, apply, representation, credentials, response string

	discover, volatile []string

	tolerance, settle, freshness, grace int

	changes, window, quiet, files, percent int

	assets, content, adopt bool
}

func (choice *reaction) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&choice.file, "loop", "", "file with live change settings as JSON or YAML, - for standard input")
	flags.StringVar(&choice.mode, "mode", "", "direct, proposal, observe, authoritative, or disabled")
	flags.StringVar(&choice.drift, "drift", "", "tolerate, restore, or escalate a live change")
	flags.IntVar(&choice.tolerance, "tolerance", 0, "minutes a tolerated change may stay, 0 for no limit")
	flags.StringVar(&choice.follow, "follow-up", "", "restore or escalate once the tolerance ends")
	flags.StringVar(&choice.destination, "destination", "", "publish for the environment or the whole application")
	flags.StringVar(&choice.apply, "apply", "", "apply published changes to running instances: manual or live")
	flags.StringVar(&choice.representation, "representation", "", "record changed keys as an override, or the whole file")
	flags.StringVar(&choice.credentials, "credentials", "", "protect credentials, or adopt them as secrets")
	flags.BoolVar(&choice.assets, "assets", false, "handle changed binaries of managed assets as well")
	flags.IntVar(&choice.settle, "settle", 0, "seconds a file must stay the same before it is read")
	flags.StringArrayVar(
		&choice.volatile, "volatile", nil, "ignore a key, as path:key.field=reason, repeatable, empty for none",
	)
	flags.IntVar(&choice.changes, "churn-changes", 0, "slow a path down after this many published changes")
	flags.IntVar(&choice.window, "churn-window", 0, "minutes in which those changes count")
	flags.IntVar(&choice.quiet, "churn-quiet", 0, "minutes between publications of a path that was slowed down")
	flags.IntVar(&choice.files, "loss-files", 0, "missing files that suspend publication, with --loss-percent")
	flags.IntVar(&choice.percent, "loss-percent", 0, "missing share of the files that suspends publication")
	flags.IntVar(&choice.freshness, "freshness", 0, "hours an agent may use the policy without confirmation")
	flags.StringVar(&choice.response, "noncompliance", "", "continue, escalate, quarantine, or shutdown")
	flags.IntVar(&choice.grace, "noncompliance-after", 0, "minutes of noncompliance before the response")
	flags.StringArrayVar(
		&choice.discover, "discover", nil,
		"list files outside the configuration that match, or leave them out with a leading !, repeatable, the last match decides",
	)
	flags.BoolVar(&choice.content, "discover-content", false, "collect the content of small text files as well")
	flags.BoolVar(&choice.adopt, "discover-adopt", false, "import new matching files without a person")
}

// amend replaces the settings whose flags were given. The file, when named, first replaces all of them.
func (choice *reaction) amend(cli *console, cmd *cobra.Command, settings *client.LoopSettings) error {
	if cmd.Flags().Changed("loop") {
		replaced, err := decodeSettings[client.LoopSettings](cli, choice.file)

		if err != nil {
			return err
		}

		*settings = replaced
	}

	if cmd.Flags().Changed("mode") {
		settings.Mode = new(client.LoopMode(choice.mode))

		// These modes decide what happens to a live change themselves.
		if choice.mode == string(client.LoopAuthoritative) || choice.mode == string(client.LoopDisabled) {
			settings.Drift = nil
		}
	}

	if cmd.Flags().Changed("drift") {
		settings.Drift = new(client.LoopDrift(choice.drift))
	}

	if tolerance := changed(cmd, "tolerance", &choice.tolerance); tolerance != nil {
		settings.ToleranceMinutes = tolerance

		if *tolerance == 0 {
			settings.ToleranceMinutes, settings.FollowUp = nil, nil
		}
	}

	if cmd.Flags().Changed("follow-up") {
		settings.FollowUp = new(client.LoopFollowUp(choice.follow))
	}

	if cmd.Flags().Changed("destination") {
		settings.Destination = new(client.LoopDestination(choice.destination))
	}

	if cmd.Flags().Changed("apply") {
		settings.Apply = new(client.LoopApply(choice.apply))
	}

	if cmd.Flags().Changed("representation") {
		settings.Representation = new(client.LoopRepresentation(choice.representation))
	}

	if cmd.Flags().Changed("credentials") {
		settings.Credentials = new(client.LoopCredentials(choice.credentials))
	}

	if assets := changed(cmd, "assets", &choice.assets); assets != nil {
		settings.Assets = assets
	}

	if settle := changed(cmd, "settle", &choice.settle); settle != nil {
		settings.SettleSeconds = settle
	}

	if freshness := changed(cmd, "freshness", &choice.freshness); freshness != nil {
		settings.FreshnessHours = freshness
	}

	if err := choice.protect(cmd, settings); err != nil {
		return err
	}

	return choice.explore(cmd, settings)
}

// decodeSettings reads a JSON or YAML object and refuses names it does not know.
func decodeSettings[Settings any](cli *console, path string) (Settings, error) {
	var settings Settings

	content, err := cli.source(path)

	if err != nil {
		return settings, err
	}

	encoded, err := document(content)

	if err != nil {
		return settings, err
	}

	decoder := json.NewDecoder(bytes.NewReader(encoded))

	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&settings); err != nil {
		return settings, usage("The settings are not valid: " + err.Error())
	}

	return settings, nil
}

// protect sets the safeguards. Flags of a group that is not set yet start from the documented defaults.
func (choice *reaction) protect(cmd *cobra.Command, settings *client.LoopSettings) error {
	flags := cmd.Flags()

	if flags.Changed("volatile") {
		rules := []client.LoopVolatile{}

		for _, written := range choice.volatile {
			if written == "" {
				continue
			}

			rule, err := parseVolatile(written)

			if err != nil {
				return err
			}

			rules = append(rules, rule)
		}

		settings.Volatile = &rules
	}

	if flags.Changed("churn-changes") || flags.Changed("churn-window") || flags.Changed("churn-quiet") {
		churn := client.LoopChurn{Changes: 5, WindowMinutes: 60, QuietMinutes: 30}

		if settings.Churn != nil {
			churn = *settings.Churn
		}

		override(cmd, "churn-changes", &churn.Changes, choice.changes)
		override(cmd, "churn-window", &churn.WindowMinutes, choice.window)
		override(cmd, "churn-quiet", &churn.QuietMinutes, choice.quiet)

		settings.Churn = &churn
	}

	if flags.Changed("loss-files") || flags.Changed("loss-percent") {
		loss := client.LoopLoss{Files: 5, Percent: 50}

		if settings.Loss != nil {
			loss = *settings.Loss
		}

		override(cmd, "loss-files", &loss.Files, choice.files)
		override(cmd, "loss-percent", &loss.Percent, choice.percent)

		settings.Loss = &loss
	}

	if !flags.Changed("noncompliance") && !flags.Changed("noncompliance-after") {
		return nil
	}

	var response client.LoopNoncompliance

	if settings.Noncompliance != nil {
		response = *settings.Noncompliance
	}

	if flags.Changed("noncompliance") {
		response.Action = client.LoopResponse(choice.response)
	}

	if flags.Changed("noncompliance-after") {
		response.AfterMinutes = &choice.grace
	} else if response.Action == client.NoncomplianceContinue {
		response.AfterMinutes = nil
	}

	settings.Noncompliance = &response

	return nil
}

func (choice *reaction) explore(cmd *cobra.Command, settings *client.LoopSettings) error {
	content, adopt := changed(cmd, "discover-content", &choice.content), changed(cmd, "discover-adopt", &choice.adopt)

	if cmd.Flags().Changed("discover") {
		rules := []client.LoopDiscoveryRule{}

		for _, written := range choice.discover {
			pattern, excluded := strings.CutPrefix(written, "!")

			if pattern == "" {
				continue
			}

			rule := client.LoopDiscoveryRule{Pattern: pattern}

			if excluded {
				rule.Exclude = &excluded
			}

			rules = append(rules, rule)
		}

		settings.Discovery = &client.LoopDiscovery{Rules: rules}
	}

	if content == nil && adopt == nil {
		return nil
	}

	if settings.Discovery == nil || len(settings.Discovery.Rules) == 0 {
		return usage("Name the files to discover with --discover.")
	}

	for index := range settings.Discovery.Rules {
		rule := &settings.Discovery.Rules[index]

		if rule.Exclude != nil && *rule.Exclude {
			continue
		}

		if content != nil {
			rule.Content = content
		}

		if adopt != nil {
			rule.Adopt = adopt
		}
	}

	return nil
}

func override(cmd *cobra.Command, name string, target *int, value int) {
	if cmd.Flags().Changed(name) {
		*target = value
	}
}

// parseVolatile reads path:key.field=reason. A field that holds a dot needs the file instead.
func parseVolatile(written string) (client.LoopVolatile, error) {
	place, reason, explained := strings.Cut(written, "=")
	split := strings.LastIndex(place, ":")

	if !explained || split < 1 || split == len(place)-1 {
		return client.LoopVolatile{}, usage("Write --volatile as path:key.field=reason.")
	}

	return client.LoopVolatile{Path: place[:split], Key: strings.Split(place[split+1:], "."), Reason: reason}, nil
}

// summariseLoop names what decides about a live change. The JSON output holds every setting.
func summariseLoop(settings client.LoopSettings) string {
	var parts []string

	if settings.Mode != nil {
		parts = append(parts, string(*settings.Mode))
	}

	if settings.Drift != nil {
		drift := string(*settings.Drift) + " changes"

		if settings.ToleranceMinutes != nil && settings.FollowUp != nil {
			drift += " for " + number(*settings.ToleranceMinutes) + "m, then " + string(*settings.FollowUp)
		}

		parts = append(parts, drift)
	}

	if settings.Apply != nil && *settings.Apply == client.ApplyLive {
		parts = append(parts, "applied live")
	}

	if settings.FreshnessHours != nil {
		parts = append(parts, "fresh for "+number(*settings.FreshnessHours)+"h")
	}

	if response := settings.Noncompliance; response != nil && response.Action != client.NoncomplianceContinue {
		parts = append(parts, string(response.Action)+" when noncompliant")
	}

	if settings.Credentials != nil && *settings.Credentials == client.CredentialsAdopt {
		parts = append(parts, "adopts credentials")
	}

	if settings.Discovery != nil {
		parts = append(parts, "discovery")
	}

	return strings.Join(parts, ", ")
}
