package template

import (
	"strings"
	"testing"
)

func TestVariables(t *testing.T) {
	number := func(value float64) *float64 { return &value }
	text := func(value string) *string { return &value }
	for name, test := range map[string]struct {
		variable Variable
		good     []string
		bad      []string
	}{
		"text":     {Variable{Kind: KindText, MinLength: 2, MaxLength: 3, Pattern: "^[a-zé]+$"}, []string{"", "ab", "éé"}, []string{"a", "abcd", "AB"}},
		"integer":  {Variable{Kind: KindInteger, Minimum: number(1), Maximum: number(5)}, []string{"1", "5"}, []string{"0", "6", "1.5", "x"}},
		"number":   {Variable{Kind: KindNumber}, []string{"1.5", "-2"}, []string{"NaN", "Inf", "x"}},
		"boolean":  {Variable{Kind: KindBoolean}, []string{"true", "0"}, []string{"yes"}},
		"choice":   {Variable{Kind: KindChoice, Choices: []string{"a", "b"}}, []string{"a"}, []string{"c"}},
		"required": {Variable{Kind: KindText, Required: true}, []string{"x"}, []string{""}},
		"secret":   {Variable{Kind: KindSecret}, []string{""}, []string{"hunter"}},
	} {
		if err := test.variable.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		for _, value := range test.good {
			if err := test.variable.Validate(value); err != nil {
				t.Errorf("%s: %q: %v", name, value, err)
			}
		}
		for _, value := range test.bad {
			err := test.variable.Validate(value)
			if err == nil {
				t.Errorf("%s: %q was accepted", name, value)
			} else if value == "hunter" && strings.Contains(err.Error(), value) {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	for name, variable := range map[string]Variable{
		"kind": {Kind: "colour"}, "choices": {Kind: KindChoice}, "pattern": {Kind: KindText, Pattern: "("},
		"limits": {Kind: KindInteger, Minimum: number(2), Maximum: number(1)}, "default": {Kind: KindInteger, Default: text("x")},
		"empty default": {Kind: KindText, Required: true, Default: text("")}, "secret": {Kind: KindSecret, Default: text("x")},
		"text minimum": {Kind: KindText, Minimum: number(1)},
	} {
		if variable.Check() == nil {
			t.Errorf("%s: %+v was accepted", name, variable)
		}
	}
}

func TestParse(t *testing.T) {
	for _, content := range []string{
		`[]`, `{"scripts":1}`, `{} {}`, `{"files":[{"path":"a"}]}`, `{"files":[{"path":"a","base64":"!"}]}`, "{\"files\":\"\xff\"}",
		`{"variables":[{"name":"a","type":"text"},{"name":"a","type":"text"}]}`, `{"workload":"` + strings.Repeat("x", SizeLimit) + `"}`,
	} {
		if _, err := Parse([]byte(content)); err == nil {
			t.Errorf("%.60s was accepted", content)
		}
	}
}
