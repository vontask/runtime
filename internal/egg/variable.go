package egg

import (
	"encoding/csv"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/template"
)

var environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

// zoneName is the variable from which Pelican takes the time zone of a server.
const zoneName = "SERVER_TIMEZONE"

// confidential lists the parts of a name that mark a value nobody should read in a configuration.
var confidential = []string{"PASSWORD", "PASS", "PASSWD", "TOKEN", "SECRET", "KEY", "APIKEY", "CREDENTIALS"}

// patterns replaces the rules that describe a set of characters.
var patterns = map[string]string{
	"alpha":      `^[\p{L}\p{M}]+$`,
	"alpha_num":  `^[\p{L}\p{M}\p{N}]+$`,
	"alpha_dash": `^[\p{L}\p{M}\p{N}_-]+$`,
	"digits":     `^[0-9]+$`,
	"url":        `^[a-zA-Z][a-zA-Z0-9+.-]*://`,
}

// declare converts the variables. Everything else refers to them.
func (converter *converter) declare() {
	names := map[string]bool{}

	for index, item := range asList(converter.source.find("variables")) {
		source := asObject(item)
		declared := strings.TrimSpace(asText(source.find("env_variable")))
		field := "variables." + declared

		// Wings writes every name in capitals, whatever the Egg says.
		name := strings.ToUpper(declared)

		if !environmentName.MatchString(name) {
			converter.report(
				Unsupported, fmt.Sprintf("variables.%d", index), "Its name cannot be used in an environment.",
			)

			continue
		}

		if _, repeated := converter.variables[name]; repeated {
			converter.report(Unsupported, field, "Another variable already has this name.")

			continue
		}

		if supplies(name) {
			converter.report(Changed, field, "Runtime supplies this value, so the template does not declare it.")

			continue
		}

		variable := template.Variable{
			Name:        rename(name, names),
			Title:       clip(asText(source.find("name")), 100),
			Description: clip(asText(source.find("description")), textLimit),
			Kind:        template.KindText,
		}

		names[variable.Name] = true

		converter.constrain(&variable, field, source.find("rules"))
		converter.initialise(&variable, name, asText(source.find("default_value")))

		if denied(source.find("user_viewable")) || denied(source.find("user_editable")) {
			converter.report(
				Changed, field,
				"The panels hide this variable from users or keep them from changing it. In Runtime, permission for the "+
					"configuration decides that for all variables.",
			)
		}

		converter.order = append(converter.order, name)
		converter.variables[name] = variable
		converter.names[declared] = variable.Name

		converter.report(
			Converted, field, "It is the variable %s of type %s.", variable.Name, variable.Kind,
		)
	}
}

// supplies reports whether the panels set a variable themselves, so that no Egg can. Only the time zone may differ.
func supplies(name string) bool {
	_, found := resolve.PanelEnvironment()[name]

	return name == startupName || found && name != "TZ"
}

func denied(flag any) bool {
	return flag != nil && (asText(flag) == "false" || asText(flag) == "0")
}

// rename returns a valid variable name that is not in use.
func rename(name string, taken map[string]bool) string {
	parts := strings.FieldsFunc(strings.ToLower(name), func(letter rune) bool { return letter == '_' })
	base := strings.Join(parts, "-")

	if !resolve.ValidVariableName(base) {
		base = "variable"
	}

	candidate := base

	for number := 2; taken[candidate]; number++ {
		candidate = base + "-" + strconv.Itoa(number)
	}

	return candidate
}

// initialise applies the default, unless it is not one that a version may contain.
func (converter *converter) initialise(variable *template.Variable, name string, value string) {
	field := "variables." + name

	secret := slices.ContainsFunc(strings.Split(strings.ToUpper(name), "_"), func(part string) bool {
		return slices.Contains(confidential, part)
	})

	if secret {
		*variable = template.Variable{
			Name: variable.Name, Title: variable.Title, Description: variable.Description, Kind: template.KindSecret,
			Required: variable.Required,
		}

		converter.report(
			Changed, field,
			"Its name suggests a secret, so an application must refer to a stored secret. Its rules are not checked.",
		)

		if value != "" {
			converter.report(Changed, field, "Its default was left out, because a template must not contain a secret.")
		}

		return
	}

	if value == "" {
		return
	}

	if err := variable.Validate(value); err != nil || strings.ContainsRune(value, 0) {
		converter.report(Changed, field, "Its default was left out, because it breaks the variable's own rules.")

		return
	}

	variable.Default = &value
}

// constrain converts validation rules. Whether a limit concerns the value or its length depends on the type, so the
// rules that decide the type come first.
func (converter *converter) constrain(variable *template.Variable, field string, source any) {
	rules := splitRules(source)

	for _, rule := range rules {
		name, argument, _ := strings.Cut(rule, ":")

		switch name {
		case "required":
			variable.Required = true
		case "integer", "int":
			variable.Kind = template.KindInteger
		case "numeric", "decimal":
			variable.Kind = template.KindNumber
		case "boolean", "bool":
			variable.Kind = template.KindBoolean
		case "in":
			reader := csv.NewReader(strings.NewReader(argument))
			choices, err := reader.Read()

			choices = slices.DeleteFunc(choices, func(choice string) bool { return choice == "" })

			if err == nil && len(choices) > 0 {
				variable.Choices = choices
			}
		}
	}

	if len(variable.Choices) > 0 {
		variable.Kind = template.KindChoice
	}

	for _, rule := range rules {
		name, argument, _ := strings.Cut(rule, ":")

		switch name {
		case "", "required", "nullable", "sometimes", "string", "integer", "int", "numeric", "boolean", "bool", "in":
			continue
		}

		if !constrainText(variable, name, argument) {
			converter.report(
				Unsupported, field, "The rule %q has no equivalent, so it is not checked.", clip(rule, 200),
			)
		}
	}
}

// constrainText applies a rule about size or form. It changes nothing when the rule cannot be expressed.
func constrainText(variable *template.Variable, name string, argument string) bool {
	changed := *variable

	bounds := strings.Split(argument, ",")
	low, high := bounds[0], bounds[len(bounds)-1]

	switch name {
	case "min":
		high = ""
	case "max":
		low = ""
	case "between":
		if len(bounds) != 2 {
			return false
		}
	case "size":
		if len(bounds) != 1 {
			return false
		}
	case "regex":
		expression, valid := convertPattern(argument)

		if !valid || changed.Pattern != "" {
			return false
		}

		changed.Pattern = expression
	default:
		expression, known := patterns[name]

		if !known || argument != "" || changed.Pattern != "" {
			return false
		}

		changed.Pattern = expression
	}

	if changed.Pattern == variable.Pattern && !limitSize(&changed, low, high) {
		return false
	}

	// Checking a definition again accepts exactly what a stored version may contain.
	if changed.Check() != nil {
		return false
	}

	*variable = changed

	return true
}

func limitSize(variable *template.Variable, low string, high string) bool {
	numeric := variable.Kind == template.KindInteger || variable.Kind == template.KindNumber

	for index, bound := range []string{low, high} {
		if bound == "" {
			continue
		}

		number, err := strconv.ParseFloat(strings.TrimSpace(bound), 64)

		if err != nil {
			return false
		}

		switch {
		case numeric && index == 0:
			variable.Minimum = &number
		case numeric:
			variable.Maximum = &number
		case index == 0:
			variable.MinLength = int(number)
		default:
			variable.MaxLength = int(number)
		}
	}

	return true
}

// splitRules separates rules at bars, except inside a regular expression.
func splitRules(source any) []string {
	var rules []string

	for _, item := range asList(source) {
		rules = append(rules, asText(item))
	}

	if len(rules) > 0 {
		return rules
	}

	for _, part := range strings.Split(asText(source), "|") {
		last := len(rules) - 1

		if last >= 0 && strings.HasPrefix(rules[last], "regex:") {
			if _, closed := splitPattern(strings.TrimPrefix(rules[last], "regex:")); !closed {
				rules[last] += "|" + part

				continue
			}
		}

		rules = append(rules, strings.TrimSpace(part))
	}

	return rules
}

// splitPattern separates a delimited expression into its body and its modifiers.
func splitPattern(source string) ([2]string, bool) {
	if len(source) < 2 {
		return [2]string{}, false
	}

	closing := source[0]

	if position := strings.IndexByte("([{<", closing); position >= 0 {
		closing = ")]}>"[position]
	}

	end := strings.LastIndexByte(source, closing)

	if end <= 0 || strings.Trim(source[end+1:], "imsuxADSUXJ") != "" {
		return [2]string{}, false
	}

	return [2]string{source[1:end], source[end+1:]}, true
}

// convertPattern accepts only expressions that mean the same in RE2, which guarantees linear time.
func convertPattern(source string) (string, bool) {
	parts, closed := splitPattern(source)

	if !closed || strings.Trim(parts[1], "imsuD") != "" {
		return "", false
	}

	expression := parts[0]

	// Inside brackets as delimiters, an escaped one is part of the expression.
	if !strings.Contains("([{<", source[:1]) {
		expression = strings.ReplaceAll(expression, `\`+source[:1], source[:1])
	}

	// The others change nothing here, because every pattern works on Unicode.
	if flags := strings.NewReplacer("u", "", "D", "").Replace(parts[1]); flags != "" {
		expression = "(?" + flags + ")" + expression
	}

	if _, err := regexp.Compile(expression); err != nil {
		return "", false
	}

	return expression, true
}
