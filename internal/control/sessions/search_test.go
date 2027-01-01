package sessions_test

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/filesearch"
)

func TestSearchOptionsReachTheAgent(t *testing.T) {
	e := build(t, advertise, func(s *settings.Settings) {
		s.Searches.Usual, s.Searches.Highest = filesearch.Usual(), filesearch.Permitted()
		s.Searches.Highest.Entries = 6000
		s.Searches.Usual.FileMatches = 2
	})
	e.connected()
	e.member("oscar", "operator")

	// Only this server has the limits above.
	operator := e.near.Enter(t, "oscar@example.com")
	files := e.instance + "/files"
	search := files + "/search?"

	for _, name := range []string{"one.log", "two.log", "three.txt"} {
		controltest.Expect[any](t, operator, 200, put, files+"/text", object{
			"path": name, "content": "Took 12 ms\ntook 345 ms\ntook 678 ms\n",
		})
	}

	expression := url.QueryEscape(`^took \d{3} ms$`)
	found := controltest.Expect[generated.FileSearchResult](
		t, operator, 200, get, search+"contentRegex=true&content="+expression+`&nameRegex=true&name=%5C.log%24`, nil,
	)

	if len(found.Matches) != 2 || len(*found.Matches[0].Lines) != 2 || found.Truncated || len(found.LimitedBy) != 0 ||
		found.Limits.FileMatches != 2 || found.Limits.Entries != 5000 || found.ScannedBytes == nil || found.Skips == nil {
		t.Errorf("expressions: %+v", found)
	}

	found = controltest.Expect[generated.FileSearchResult](
		t, operator, 200, get, search+"content=took&caseSensitive=true&fileMatches=1&limit=1&entries=6000", nil,
	)

	if len(found.Matches) != 1 || found.Matches[0].MoreLines == nil || (*found.Matches[0].Lines)[0].Number != 2 ||
		!found.Truncated || !slices.Equal(found.LimitedBy, []generated.FileSearchLimit{filesearch.LimitResults}) {
		t.Errorf("limits: %+v", found)
	}

	for query, text := range map[string]string{
		"name=a&entries=6001":                     "entries must not be above 6000",
		"name=a&limit=201":                        "results must not be above 200",
		"name=a&seconds=31":                       "seconds must not be above 30",
		"nameRegex=true&name=(a":                  "Name: invalid regular expression: missing closing )",
		"contentRegex=true&content=%5Ba":          "Content: invalid regular expression: missing closing ]",
		"contentRegex=true&content=(%3F%3Dsecret": "Content: invalid regular expression",
	} {
		if refused := controltest.Refuse(t, operator, "invalid_request", get, search+query, nil); !strings.Contains(
			refused.Message, text,
		) {
			t.Errorf("%s: %q", query, refused.Message)
		}
	}

	// A limit beyond what any agent does never reaches it.
	controltest.Refuse(t, operator, "invalid_request", get, search+"name=a&entries=200001", nil)
	controltest.Refuse(t, operator, "invalid_request", get, search+"name=a&entries=0", nil)

	audits := string(e.root.Send(t, get, e.prefix+"/audit?action=file.searched&outcome=succeeded", nil).Body)

	if !strings.Contains(audits, `"contentRegex":true`) || !strings.Contains(audits, `"limitedBy":["results"]`) ||
		strings.Contains(audits, "took") || strings.Contains(audits, `d{3}`) {
		t.Errorf("audit: %s", audits)
	}

	// An agent from before the options would ignore them without saying so.
	_, err := e.near.Pool.Exec(t.Context(), "UPDATE agents SET capabilities = array_remove(capabilities, 'file_search')")

	if err != nil {
		t.Fatal(err)
	}

	for _, query := range []string{
		"nameRegex=true&name=a", "contentRegex=true&content=a", "name=a&caseSensitive=true", "name=a&entries=10",
		"name=a&seconds=5",
	} {
		controltest.Refuse(t, operator, "agent_unsupported", get, search+query, nil)
	}

	found = controltest.Expect[generated.FileSearchResult](t, operator, 200, get, search+"name=.log&limit=5", nil)

	if len(found.Matches) != 2 {
		t.Errorf("search of an older agent: %+v", found)
	}
}

func TestSearchDefaultsBelongToOnePerson(t *testing.T) {
	const path = "/me/file-search"

	control := controltest.Start(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")

	first := controltest.Expect[generated.FileSearchPreferences](t, root, 200, get, path, nil)

	if first.Options != (generated.FileSearchOptions{}) || first.Defaults.Entries != 5000 || first.Maxima.Entries != 50000 ||
		len(first.Lowered) != 0 {
		t.Errorf("first answer: %+v", first)
	}

	saved := object{"contentRegex": true, "entries": 40000, "seconds": 20}
	controltest.Expect[any](t, root, 200, put, path, saved)
	controltest.Refuse(t, root, "invalid_request", put, path, object{"entries": 50001})
	controltest.Refuse(t, root, "invalid_request", put, path, object{"unknown": 1})

	again := controltest.Expect[generated.FileSearchPreferences](t, root, 200, get, path, nil).Options

	if again.Entries == nil || *again.Entries != 40000 || again.ContentRegex == nil || !*again.ContentRegex {
		t.Errorf("saved options: %+v", again)
	}

	// Another server of the same installation, whose operator has lowered a maximum since.
	stricter := controltest.Join(t, control, func(s *settings.Settings) {
		s.Searches.Usual, s.Searches.Highest = filesearch.Usual(), filesearch.Permitted()
		s.Searches.Highest.Entries = 30000
	}).Enter(t, "root@example.com")

	lowered := controltest.Expect[generated.FileSearchPreferences](t, stricter, 200, get, path, nil)

	if *lowered.Options.Entries != 30000 || *lowered.Options.Seconds != 20 || lowered.Maxima.Entries != 30000 ||
		!slices.Equal(lowered.Lowered, []string{"entries"}) {
		t.Errorf("after lowering: %+v", lowered)
	}

	controltest.Expect[any](t, root, 201, post, prefix+"/members", object{
		"email": "ann@example.com", "name": "ann", "password": controltest.Password,
	})

	ann := controltest.Expect[generated.FileSearchPreferences](
		t, control.Enter(t, "ann@example.com"), 200, get, path, nil,
	)

	if ann.Options != (generated.FileSearchOptions{}) {
		t.Errorf("another person received %+v", ann.Options)
	}

	token := controltest.Expect[generated.TokenCreated](t, root, 201, post, prefix+"/tokens", object{"name": "ci"}).Value

	controltest.Refuse(t, control.Bearer(token), "forbidden", get, path, nil)
	controltest.Refuse(t, control.Bearer(token), "forbidden", put, path, object{})

	controltest.Expect[any](t, root, 200, put, path, object{})

	if cleared := controltest.Expect[generated.FileSearchPreferences](t, root, 200, get, path, nil); cleared.Options !=
		(generated.FileSearchOptions{}) {
		t.Errorf("cleared options: %+v", cleared.Options)
	}
}
