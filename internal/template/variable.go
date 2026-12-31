package template

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kind is the type of a variable. Every value is text, and the kind says which text is accepted.
type Kind string

const (
	KindText Kind = "text"

	KindInteger Kind = "integer"

	KindNumber Kind = "number"

	// KindBoolean accepts true, false, 1, and 0, because applications differ in what they read.
	KindBoolean Kind = "boolean"

	KindChoice Kind = "choice"

	// KindSecret accepts only a reference to a stored secret, so its value never appears in configuration.
	KindSecret Kind = "secret"
)

const (
	patternLimit = 500

	choiceLimit = 200
)

// Variable declares a value that a template needs. Its name is the name of an ordinary configuration variable.
type Variable struct {
	Name string `json:"name"`

	Title string `json:"title,omitempty"`

	Description string `json:"description,omitempty"`

	Kind Kind `json:"type"`

	// Default applies until a configuration entry defines the variable. A secret has none.
	Default *string `json:"default,omitempty"`

	// Required refuses an empty value. Without it a variable that nothing defines is empty.
	Required bool `json:"required,omitempty"`

	Minimum *float64 `json:"minimum,omitempty"`

	Maximum *float64 `json:"maximum,omitempty"`

	MinLength int `json:"minLength,omitempty"`

	// MaxLength is unlimited when it is zero.
	MaxLength int `json:"maxLength,omitempty"`

	// Pattern is an RE2 expression that must match somewhere in the value.
	Pattern string `json:"pattern,omitempty"`

	Choices []string `json:"choices,omitempty"`
}

// Check reports why no version may contain the declaration.
func (variable Variable) Check() error {
	if !slices.Contains([]Kind{KindText, KindInteger, KindNumber, KindBoolean, KindChoice, KindSecret}, variable.Kind) {
		return errors.New("the type must be text, integer, number, boolean, choice, or secret")
	}

	numeric := variable.Kind == KindInteger || variable.Kind == KindNumber

	if !numeric && (variable.Minimum != nil || variable.Maximum != nil) {
		return errors.New("minimum and maximum need the type integer or number")
	}

	if variable.Minimum != nil && variable.Maximum != nil && *variable.Minimum > *variable.Maximum {
		return errors.New("minimum is greater than maximum")
	}

	if variable.Kind != KindText && (variable.MinLength != 0 || variable.MaxLength != 0 || variable.Pattern != "") {
		return errors.New("minLength, maxLength, and pattern need the type text")
	}

	if variable.MinLength < 0 || variable.MaxLength < 0 ||
		(variable.MaxLength > 0 && variable.MinLength > variable.MaxLength) {
		return errors.New("the length limits contradict each other")
	}

	if _, err := regexp.Compile(variable.Pattern); err != nil || len(variable.Pattern) > patternLimit {
		return fmt.Errorf("pattern must be a valid RE2 expression of at most %d characters", patternLimit)
	}

	if (variable.Kind == KindChoice) != (len(variable.Choices) > 0) || len(variable.Choices) > choiceLimit {
		return fmt.Errorf("the type choice, and no other, needs between 1 and %d choices", choiceLimit)
	}

	if variable.Default == nil {
		return nil
	}

	if variable.Kind == KindSecret {
		return errors.New("a secret cannot have a default")
	}

	if *variable.Default == "" && variable.Required {
		return errors.New("a required variable cannot be empty by default")
	}

	if err := variable.Validate(*variable.Default); err != nil {
		return fmt.Errorf("the default is invalid: %w", err)
	}

	return nil
}

// Validate reports why a value is not accepted. The error never contains the value. An empty value is accepted unless
// the variable is required.
func (variable Variable) Validate(value string) error {
	if value == "" {
		if variable.Required {
			return errors.New("a value is required")
		}

		return nil
	}

	switch variable.Kind {
	case KindInteger, KindNumber:
		return variable.measure(value)
	case KindBoolean:
		if !slices.Contains([]string{"true", "false", "1", "0"}, value) {
			return errors.New("the value must be true, false, 1, or 0")
		}
	case KindChoice:
		if !slices.Contains(variable.Choices, value) {
			return errors.New("the value must be one of: " + strings.Join(variable.Choices, ", "))
		}
	case KindSecret:
		return errors.New("the value must come from a secret")
	}

	if variable.Kind != KindText {
		return nil
	}

	length := utf8.RuneCountInString(value)

	if length < variable.MinLength {
		return fmt.Errorf("the value must have at least %d characters", variable.MinLength)
	}

	if variable.MaxLength > 0 && length > variable.MaxLength {
		return fmt.Errorf("the value must have at most %d characters", variable.MaxLength)
	}

	// The pattern was compiled when the version was stored.
	if pattern, err := regexp.Compile(variable.Pattern); err != nil || !pattern.MatchString(value) {
		return errors.New("the value must match the pattern " + variable.Pattern)
	}

	return nil
}

func (variable Variable) measure(value string) error {
	number, err := strconv.ParseFloat(value, 64)

	if variable.Kind == KindInteger {
		_, err = strconv.ParseInt(value, 10, 64)
	}

	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return errors.New("the value must be of type " + string(variable.Kind))
	}

	if variable.Minimum != nil && number < *variable.Minimum {
		return fmt.Errorf("the value must be at least %v", *variable.Minimum)
	}

	if variable.Maximum != nil && number > *variable.Maximum {
		return fmt.Errorf("the value must be at most %v", *variable.Maximum)
	}

	return nil
}
