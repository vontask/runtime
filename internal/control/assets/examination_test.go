package assets_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	entered = "Vx7mQp2LzR9tKw4n"

	leaking = "database:\n  password: " + entered + "\n"
)

// zipped returns an archive of files given as pairs of path and content.
func zipped(t *testing.T, files ...string) []byte {
	t.Helper()

	var buffer bytes.Buffer

	archive := zip.NewWriter(&buffer)

	for index := 0; index < len(files); index += 2 {
		member, err := archive.Create(files[index])
		check(t, err)
		_, err = member.Write([]byte(files[index+1]))
		check(t, err)
	}

	check(t, archive.Close())

	return buffer.Bytes()
}

func packed(t *testing.T, files ...string) []byte {
	t.Helper()

	var buffer bytes.Buffer

	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)

	for index := 0; index < len(files); index += 2 {
		check(t, archive.WriteHeader(&tar.Header{
			Name: files[index], Mode: 0o600, Size: int64(len(files[index+1])), Typeflag: tar.TypeReg,
		}))

		_, err := archive.Write([]byte(files[index+1]))
		check(t, err)
	}

	check(t, archive.Close())
	check(t, compressed.Close())

	return buffer.Bytes()
}

func TestUploadsAreExamined(t *testing.T) {
	f := newFixture(t)
	bundle := []string{"readme.txt", "hello\n", "conf/app.yml", leaking}
	damaged := zipped(t, bundle...)

	for name, item := range map[string]struct {
		content []byte
		state   generated.AssetExamination
		path    string
		partial bool
	}{
		"settings.yml": {[]byte(leaking), generated.AssetExaminationHeld, "settings.yml", false},
		"plain.yml":    {[]byte("motd: hello\n"), generated.AssetExaminationClear, "", false},
		"world.dat":    {generate(1, 4096), generated.AssetExaminationClear, "", false},
		"bundle.zip":   {zipped(t, bundle...), generated.AssetExaminationHeld, "conf/app.yml", false},
		"bundle.tgz":   {packed(t, bundle...), generated.AssetExaminationHeld, "conf/app.yml", false},
		"plugin.jar":   {zipped(t, "config.yml", "password: "+entered+"\n"), generated.AssetExaminationClear, "config.yml", false},
		"damaged.zip":  {damaged[:len(damaged)-30], generated.AssetExaminationClear, "", true},
		"large.txt":    {bytes.Repeat([]byte("words "), 1<<20), generated.AssetExaminationClear, "", true},
	} {
		version := f.upload(t, f.left, name, item.content)

		if version.Examination == nil || *version.Examination != item.state {
			t.Errorf("%s is %+v", name, version)

			continue
		}

		if partial := version.Partial != nil && *version.Partial; partial != item.partial {
			t.Errorf("%s: partial is %v", name, partial)
		}

		var path string

		if version.Findings != nil && len(*version.Findings) > 0 {
			path = (*version.Findings)[0].Path
		}

		if path != item.path {
			t.Errorf("%s: the findings are %+v", name, version.Findings)
		}
	}
}

func TestHeldVersionsWaitForADecision(t *testing.T) {
	f := newFixture(t)
	held := f.upload(t, f.left, "bundle.zip", zipped(t, "conf/app.yml", leaking))
	draft := f.draft(t, reference(f.left, "bundle.zip", held))
	allow := f.prefix + "/assets/" + held.AssetID.String() + "/versions/1/credentials"
	all := object{"all": "allow"}

	controltest.Refuse(t, f.root, "credentials_detected", post, draft+"/publish", object{})

	// The findings name places only, and the content is kept from people who could not have uploaded it.
	viewer, operator := f.member(t, "viewer", "viewer", f.left), f.member(t, "operator", "operator", f.left)

	controltest.Refuse(t, viewer, "forbidden", get, f.content(held), nil)
	controltest.Refuse(t, operator, "forbidden", put, allow, all)
	controltest.Refuse(t, f.root, "credentials_detected", put, allow, object{})
	controltest.Refuse(t, f.root, "credential_inseparable", put, allow, object{"all": "extract"})

	allowed := controltest.Expect[generated.AssetVersion](t, f.root, 200, put, allow, all)

	if *allowed.Examination != generated.AssetExaminationAllowed || f.audited(t, "asset.credentials_allowed") != 1 {
		t.Fatalf("the version is %+v", allowed)
	}

	controltest.Refuse(t, f.root, "nothing_to_decide", put, allow, all)
	controltest.Expect[any](t, f.root, 201, post, draft+"/publish", object{})
	f.release(t, f.left)

	// An unchanged value stays allowed in the next version. Another one needs a decision.
	same := f.upload(t, f.left, "bundle.zip", zipped(t, "conf/app.yml", leaking, "new.txt", "new\n"))
	other := f.upload(t, f.left, "bundle.zip", zipped(t, "conf/app.yml", "database:\n  password: Zt5gWk9PfJ2rLb7x\n"))

	if *same.Examination != generated.AssetExaminationAllowed || *other.Examination != generated.AssetExaminationHeld {
		t.Errorf("the versions are %+v and %+v", same, other)
	}

	for _, version := range []generated.AssetVersion{same, other} {
		encoded, err := json.Marshal(version)
		check(t, err)

		if contains(encoded, entered) || contains(encoded, "Zt5gWk9PfJ2rLb7x") {
			t.Errorf("a version repeats a value: %s", encoded)
		}
	}
}

func TestExaminationsAreRepeatedAfterFailures(t *testing.T) {
	f := newFixture(t)
	version := f.upload(t, f.left, "settings.yml", []byte(leaking))

	f.execute(t, `UPDATE asset_versions SET examination = 'pending', findings = NULL, examined_after = now() + '1 hour'`)

	if examined, err := f.handler.ExamineAssets(t.Context()); err != nil || examined {
		t.Fatalf("a claimed version was examined: %v, %v", examined, err)
	}

	draft := f.draft(t, reference(f.left, "settings.yml", version))
	controltest.Refuse(t, f.root, "asset_unverified", post, draft+"/publish", object{})

	// From here on only the test examines anything.
	f.control.Stop()

	broken, _ := share(f.control, shelf{failing{}}, limit)

	f.execute(t, `UPDATE asset_versions SET examined_after = NULL`)

	if _, err := broken.ExamineAssets(t.Context()); err == nil {
		t.Fatal("a storage failure went unnoticed")
	}

	if f.count(t, `SELECT count(*) FROM asset_versions WHERE examination = 'pending' AND examined_after > now()`) != 1 {
		t.Fatal("the failed examination does not wait for its next attempt")
	}

	f.execute(t, `UPDATE asset_versions SET examined_after = NULL`)

	if examined, err := f.handler.ExamineAssets(t.Context()); err != nil || !examined {
		t.Fatalf("the version was not examined: %v, %v", examined, err)
	}

	if f.count(t, `SELECT count(*) FROM asset_versions WHERE examination = 'held'`) != 1 {
		t.Fatal("the examination has no result")
	}
}

// failing is a store that cannot be reached.
type failing struct {
	asset.Store
}

func (failing) Open(context.Context, string, int64) (io.ReadCloser, error) {
	return nil, errors.New("the store cannot be reached")
}
