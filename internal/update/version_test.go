package update_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/update"
)

func parse(t *testing.T, text string) update.Version {
	t.Helper()

	version, err := update.ParseVersion(text)

	if err != nil {
		t.Fatal(err)
	}

	return version
}

func TestVersionsFollowSemanticPrecedence(t *testing.T) {
	ordered := []string{
		"0.9.0", "1.0.0-alpha.1", "1.0.0-alpha.2", "1.0.0-alpha.10", "1.0.0-beta.1", "1.0.0-rc.1", "1.0.0",
		"1.0.1-alpha.1", "1.2.0", "1.10.0", "2.0.0",
	}

	for first := range ordered {
		for second := range ordered {
			got := parse(t, ordered[first]).Compare(parse(t, ordered[second]))

			if (got < 0) != (first < second) || (got > 0) != (first > second) {
				t.Errorf("Compare(%s, %s) = %d", ordered[first], ordered[second], got)
			}
		}
	}
}

func TestOnlyReleasedFormsAreVersions(t *testing.T) {
	for _, text := range []string{
		"", "1.2", "v1.2.3", "1.2.3+build", "0.0.0-dev+abc", "1.2.3-preview.1", "1.2.3-alpha", "01.2.3", "1.2.3-rc.01",
		"1.2.3-alpha.1/../../x", "1.2.3\n",
	} {
		if _, err := update.ParseVersion(text); err == nil {
			t.Errorf("ParseVersion(%q) succeeded", text)
		}
	}
}

func TestChannelsOfferWhatIsAtLeastAsStable(t *testing.T) {
	cases := []struct {
		version string
		channel update.Channel
		offered map[update.Channel]bool
	}{
		{"1.2.3", update.ChannelStable, map[update.Channel]bool{"stable": true, "beta": true, "alpha": true}},
		{"1.2.3-beta.1", update.ChannelBeta, map[update.Channel]bool{"stable": false, "beta": true, "alpha": true}},
		{"1.2.3-rc.1", update.ChannelBeta, map[update.Channel]bool{"stable": false, "beta": true, "alpha": true}},
		{"1.2.3-alpha.1", update.ChannelAlpha, map[update.Channel]bool{"stable": false, "beta": false, "alpha": true}},
	}

	for _, test := range cases {
		if got := parse(t, test.version).Channel(); got != test.channel {
			t.Errorf("channel of %s = %s", test.version, got)
		}

		for channel, want := range test.offered {
			if got := channel.Offers(test.channel); got != want {
				t.Errorf("%s offers %s = %t", channel, test.version, got)
			}
		}
	}
}

func TestPolicies(t *testing.T) {
	cases := []struct {
		from, to          string
		patch, minor, all bool
	}{
		{"1.2.3", "1.2.4", true, true, true},
		{"1.2.3", "1.3.0", false, true, true},
		{"1.2.3", "2.0.0", false, false, true},
		{"1.2.3-alpha.1", "1.2.3-alpha.2", true, true, true},
		{"1.2.3-rc.1", "1.2.3", true, true, true},
		{"0.1.0", "0.2.0", false, true, true},
		{"1.2.3", "1.2.3", false, false, false},
		{"1.2.3", "1.2.2", false, false, false},
	}

	for _, test := range cases {
		from, to := parse(t, test.from), parse(t, test.to)

		for policy, want := range map[update.Policy]bool{
			update.PolicyOff: false, update.PolicyPatch: test.patch, update.PolicyMinor: test.minor,
			update.PolicyAll: test.all,
		} {
			if got := policy.Admits(from, to); got != want {
				t.Errorf("%s from %s to %s = %t", policy, test.from, test.to, got)
			}
		}
	}
}

func TestUpdaterAcceptsNothingButARequest(t *testing.T) {
	directory := t.TempDir()
	mailbox := update.NewMailbox(directory)

	if err := mailbox.Prepare(); err != nil {
		t.Fatal(err)
	}

	const id = "01890000-0000-7000-8000-000000000001"

	path := filepath.Join(directory, "requests", "request.json")

	for name, content := range map[string]string{
		"an image":              `{"id":"` + id + `","version":"1.2.3","image":"example.com/x"}`,
		"an address":            `{"id":"` + id + `","version":"1.2.3","url":"https://example.com"}`,
		"a path":                `{"id":"` + id + `","version":"../../x"}`,
		"a development version": `{"id":"` + id + `","version":"0.0.0-dev"}`,
		"no ID":                 `{"version":"1.2.3"}`,
		"another snapshot":      `{"id":"` + id + `","version":"1.2.3","snapshot":"none"}`,
		"two values":            `{"id":"` + id + `","version":"1.2.3"}{}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		if request, err := mailbox.Request(); err == nil {
			t.Errorf("%s was accepted as %+v", name, request)
		}
	}

	if err := mailbox.Send(update.Request{ID: id, Version: "1.2.3", Snapshot: update.SnapshotAutomatic}); err != nil {
		t.Fatal(err)
	}

	if _, err := mailbox.Request(); err != nil {
		t.Errorf("a valid request was refused: %v", err)
	}

	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(path+".real", path); err != nil {
		t.Skip("this account cannot create links")
	}

	if _, err := mailbox.Request(); err == nil {
		t.Error("a link was followed")
	}
}
