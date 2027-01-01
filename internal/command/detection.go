package command

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// recognition holds the flags that set what counts as a credential.
type recognition struct {
	file, intake string

	rules []client.DetectionRule
}

// ruleFlag appends to the shared rules, so that both treatments keep the order in which they were written.
type ruleFlag struct {
	rules *[]client.DetectionRule

	treatment client.DetectionTreatment
}

func (flag ruleFlag) String() string {
	return ""
}

func (flag ruleFlag) Type() string {
	return "rule"
}

func (flag ruleFlag) Set(written string) error {
	if written == "" {
		return nil
	}

	place, reason, explained := strings.Cut(written, "=")

	if !explained || place == "" {
		return usage("Write the rule as path:key.field=reason, or as path=reason for a whole file.")
	}

	rule := client.DetectionRule{Pattern: place, Treatment: flag.treatment, Reason: reason}

	if split := strings.LastIndex(place, ":"); split > 0 && split < len(place)-1 {
		rule.Pattern, rule.Key = place[:split], new(strings.Split(place[split+1:], "."))
	}

	*flag.rules = append(*flag.rules, rule)

	return nil
}

func (choice *recognition) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&choice.file, "detection", "", "file with detection settings as JSON or YAML, - for standard input")
	flags.StringVar(&choice.intake, "intake", "", "protect refuses content with credentials, warn only lists them")
	flags.Var(
		ruleFlag{&choice.rules, client.TreatmentSecret}, "secret",
		"always a credential, as path:key.field=reason, repeatable, the last match decides",
	)
	flags.Var(
		ruleFlag{&choice.rules, client.TreatmentOrdinary}, "ordinary",
		"never a credential, as path:key.field=reason, repeatable, needs secret.declassify",
	)
}

// amend replaces the settings whose flags were given. Rule flags replace all rules, and an empty one adds none.
func (choice *recognition) amend(cli *console, cmd *cobra.Command, settings *client.DetectionSettings) error {
	if cmd.Flags().Changed("detection") {
		replaced, err := decodeSettings[client.DetectionSettings](cli, choice.file)

		if err != nil {
			return err
		}

		*settings = replaced
	}

	if cmd.Flags().Changed("intake") {
		settings.Intake = new(client.DetectionIntake(choice.intake))
	}

	if cmd.Flags().Changed("secret") || cmd.Flags().Changed("ordinary") {
		rules := append([]client.DetectionRule{}, choice.rules...)

		settings.Rules = &rules
	}

	return nil
}

func summariseDetection(settings client.DetectionSettings) string {
	secret, ordinary := 0, 0

	if settings.Rules != nil {
		for _, rule := range *settings.Rules {
			if rule.Treatment == client.TreatmentSecret {
				secret++
			} else {
				ordinary++
			}
		}
	}

	text := number(secret) + " secret and " + number(ordinary) + " ordinary rules"

	if settings.Intake != nil {
		text += ", intake " + string(*settings.Intake)
	}

	return text
}
