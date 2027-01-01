package extension_test

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

var cssFiles = []string{
	"assets/bg.png",
	"assets/bg.png.woff2",
	"assets/font.woff2",
	"theme.css",
	"a/b/c.png",
}

func rewriteCSS(t *testing.T, source string) (string, []extension.CSSProblem) {
	t.Helper()

	rewritten, problems := extension.ValidateCSS([]byte(source), cssFiles, "/extensions/abc/")

	return string(rewritten), problems
}

func TestCSSRewritesPackageReferences(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{
			"unquoted url",
			"body { background: url(assets/bg.png); }",
			`body { background: url("/extensions/abc/assets/bg.png"); }`,
		},
		{
			"single quoted url with spaces",
			"body { background: url(  'assets/bg.png'  ); }",
			`body { background: url("/extensions/abc/assets/bg.png"); }`,
		},
		{
			"double quoted url",
			`body { background: url("assets/bg.png?v=1#frag"); }`,
			`body { background: url("/extensions/abc/assets/bg.png?v=1#frag"); }`,
		},
		{
			"escaped unquoted url",
			"body { background: url(assets/bg\\.png); }",
			`body { background: url("/extensions/abc/assets/bg.png"); }`,
		},
		{
			"escaped quoted url",
			"body { background: url(\"assets/bg\\.png\"); }",
			`body { background: url("/extensions/abc/assets/bg.png"); }`,
		},
		{
			"image set strings and urls",
			`body { background-image: image-set("assets/bg.png" 1x, url(assets/bg.png) 2x); }`,
			`body { background-image: image-set("/extensions/abc/assets/bg.png" 1x, url("/extensions/abc/assets/bg.png") 2x); }`,
		},
		{
			"webkit image set",
			`body { background: -webkit-image-set("assets/bg.png" 1x); }`,
			`body { background: -webkit-image-set("/extensions/abc/assets/bg.png" 1x); }`,
		},
		{
			"src function keeps format string",
			`@font-face { src: src("assets/font.woff2" format("woff2")); }`,
			`@font-face { src: src("/extensions/abc/assets/font.woff2" format("woff2")); }`,
		},
		{
			"image function",
			`body { background: image("assets/bg.png"); }`,
			`body { background: image("/extensions/abc/assets/bg.png"); }`,
		},
		{
			"data image unchanged",
			`body { background: url("data:image/png;base64,iVBORw0KGgo="); }`,
			`body { background: url("data:image/png;base64,iVBORw0KGgo="); }`,
		},
		{
			"data font unchanged",
			`@font-face { src: url(data:font/woff2;base64,AAAA); }`,
			`@font-face { src: url(data:font/woff2;base64,AAAA); }`,
		},
		{
			"fragment unchanged",
			`body { filter: url(#blur); }`,
			`body { filter: url(#blur); }`,
		},
		{
			"content string not a url",
			`body::before { content: "https://example.com/not-a-url"; }`,
			`body::before { content: "https://example.com/not-a-url"; }`,
		},
		{
			"nested url inside image set",
			`body { background: image-set(url("assets/bg.png") 1x); }`,
			`body { background: image-set(url("/extensions/abc/assets/bg.png") 1x); }`,
		},
		{
			"comments preserved",
			"/* url(https://example.com) */ body { background: url(assets/bg.png); }",
			`/* url(https://example.com) */ body { background: url("/extensions/abc/assets/bg.png"); }`,
		},
		{
			"leading dot slash",
			`body { background: url(./assets/bg.png); }`,
			`body { background: url("/extensions/abc/assets/bg.png"); }`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rewritten, problems := rewriteCSS(t, testCase.source)

			if len(problems) != 0 {
				t.Fatalf("unexpected problems: %+v", problems)
			}

			if rewritten != testCase.want {
				t.Errorf("rewritten = %q, want %q", rewritten, testCase.want)
			}
		})
	}
}

func TestCSSTokenisesEscapesCommentsAndLines(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		line    int
		message string
	}{
		{"import", `@import "other.css";`, 1, "@import"},
		{"escaped import", "@\\69 mport \"other.css\";", 1, "@import"},
		{"import on later line", "body {}\n.card {}\n@import \"x.css\";", 3, "@import"},
		{"crlf line", "body {}\r\n.card {}\r\n@import \"x.css\";", 3, "@import"},
		{"formfeed and carriage return lines", "\f\r\"unterminated", 3, "string"},
		{"escaped url function refused", `body { background: \75 rl(assets/bg.png); }`, 1, "escaped"},
		{"remote url", `body { background: url(https://example.com/bg.png); }`, 1, "scheme"},
		{"protocol relative", `body { background: url(//example.com/bg.png); }`, 1, "remote"},
		{"absolute path", `body { background: url(/extensions/bg.png); }`, 1, "path"},
		{"traversal", `body { background: url(../secret.png); }`, 1, "traverse"},
		{"encoded traversal", `body { background: url(assets/%2e%2e/secret.png); }`, 1, "traverse"},
		{"missing file", `body { background: url(assets/missing.png); }`, 1, "not a file"},
		{"empty url", `body { background: url(); }`, 1, "empty"},
		{"data html", `body { background: url(data:text/html;base64,AAAA); }`, 1, "image or font"},
		{"data without comma", `body { background: url(data:image/png;base64); }`, 1, "no data"},
		{"data bad base64", `body { background: url(data:image/png;base64,!!!!); }`, 1, "base64"},
		{"unterminated string", `body { content: "abc; }`, 1, "string"},
		{"bad string newline", "body { content: \"abc\n\"; }", 1, "string"},
		{"unterminated comment", "/* never ends", 1, "comment"},
		{"unterminated url", `body { background: url(assets/bg.png; }`, 1, "url()"},
		{"unclosed brace", "body { color: red;", 1, "unclosed"},
		{"unexpected closer", "body }", 1, "unexpected"},
		{"mismatched brackets", "body (]", 1, "unexpected"},
		{"trailing backslash", "body\\", 1, "escape"},
		{"escaped name in url", `body { background: url(assets/bg\` + "\n.png); }", 1, "url()"},
		{"image set missing file", "body {\n background: image-set(\"assets/missing.png\" 1x);\n}", 2, "not a file"},
		{"src nested format string not url", `@font-face { src: src("assets/font.woff2" format("bad https://x")); }`, 1, ""},
		{
			"image set var fallback remote",
			`body { background-image: image-set(var(--bg, ` + `"https://example.com/bg.png") 1x); }`, 1, "var()",
		},
		{
			"image set var custom property",
			`body { --bg: "https://example.com/bg.png"; background-image: image-set(var(--bg) 1x); }`, 1, "var()",
		},
		{
			"image set env fallback remote",
			`body { background-image: image-set(env(--bg, ` + `"https://example.com/bg.png") 1x); }`, 1, "env()",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, problems := rewriteCSS(t, testCase.source)

			if testCase.message == "" {
				if len(problems) != 0 {
					t.Errorf("unexpected problems: %+v", problems)
				}

				return
			}

			if len(problems) == 0 {
				t.Fatalf("no problems found for %q", testCase.source)
			}

			if problems[0].Line != testCase.line {
				t.Errorf("line = %d, want %d; problems = %+v", problems[0].Line, testCase.line, problems)
			}

			if !strings.Contains(problems[0].Message, testCase.message) {
				t.Errorf("message %q does not contain %q", problems[0].Message, testCase.message)
			}
		})
	}
}

func TestCSSNoFilesRefusesReferences(t *testing.T) {
	_, problems := extension.ValidateCSS([]byte(`body { background: url(a.png); }`), nil, "/x/")

	if len(problems) != 1 || problems[0].Line != 1 {
		t.Errorf("problems = %+v", problems)
	}

	rewritten, problems := extension.ValidateCSS([]byte(`body { background: url(data:image/gif;base64,AAAA); }`), nil, "/x/")

	if len(problems) != 0 || !strings.Contains(string(rewritten), "data:image/gif") {
		t.Errorf("data url: %q %+v", rewritten, problems)
	}
}
