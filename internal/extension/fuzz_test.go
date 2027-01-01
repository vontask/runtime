package extension_test

import (
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func FuzzOpenArchive(fuzz *testing.F) {
	valid, err := extension.BuildArchive(themeFiles(fuzz))

	if err != nil {
		fuzz.Fatal(err)
	}

	fuzz.Add(valid)
	fuzz.Add([]byte("PK\x03\x04"))
	fuzz.Add(rawZip(fuzz, []rawEntry{{name: "manifest.json", data: []byte("{}")}}))
	fuzz.Add([]byte{})

	fuzz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			t.Skip()
		}

		archive, err := extension.OpenArchive(data)

		if err != nil {
			return
		}

		if archive.SizeBytes != len(data) || archive.Digest != extension.ArchiveDigest(data) || archive.Manifest == nil {
			t.Fatalf("archive metadata mismatch")
		}

		if len(archive.Files) > extension.MaxArchiveFiles {
			t.Fatalf("too many files")
		}

		total := 0

		for _, file := range archive.Files {
			total += len(file.Data)

			if err := extension.ValidatePackagePath(file.Path); err != nil {
				t.Fatalf("accepted unsafe path %q: %v", file.Path, err)
			}
		}

		if total > extension.MaxExpandedBytes {
			t.Fatalf("expanded limit exceeded")
		}
	})
}

func FuzzDecodeManifest(fuzz *testing.F) {
	fuzz.Add([]byte(pluginManifest))
	fuzz.Add([]byte(themeManifest))
	fuzz.Add([]byte(`{"api":"v0alpha1","id":"a/b"}`))
	fuzz.Add([]byte(`not json`))
	fuzz.Add([]byte(`{"settings":{"x":{"default":1e999}}}`))

	fuzz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			t.Skip()
		}

		manifest, err := extension.DecodeManifest(data)

		if err != nil {
			return
		}

		if manifest == nil {
			t.Fatal("nil manifest without an error")
		}

		if err := manifest.Validate(); err != nil {
			t.Fatalf("decoded manifest failed validation: %v", err)
		}
	})
}

func FuzzValidateCSS(fuzz *testing.F) {
	fuzz.Add([]byte(`body { background: url(assets/bg.png); }`))
	fuzz.Add([]byte(`@font-face { src: url("data:font/woff2;base64,AAAA") format("woff2"); }`))
	fuzz.Add([]byte(`/* comment`))
	fuzz.Add([]byte(`body { background: image-set("assets/bg.png" 1x); }`))
	fuzz.Add([]byte(`@import "x.css";`))
	fuzz.Add([]byte(`body { content: "\"`))

	files := []string{"assets/bg.png", "assets/font.woff2"}

	fuzz.Fuzz(func(t *testing.T, source []byte) {
		if len(source) > 32<<10 {
			t.Skip()
		}

		rewritten, problems := extension.ValidateCSS(source, files, "/extensions/abc/")

		maxLine := 1

		for index := 0; index < len(source); index++ {
			switch source[index] {
			case '\r':
				if index+1 < len(source) && source[index+1] == '\n' {
					index++
				}

				maxLine++
			case '\n', '\f':
				maxLine++
			}
		}

		for _, problem := range problems {
			if problem.Line < 1 || problem.Line > maxLine {
				t.Fatalf("line %d outside 1..%d: %+v", problem.Line, maxLine, problem)
			}

			if problem.Message == "" {
				t.Fatalf("empty problem message")
			}
		}

		if len(problems) == 0 && len(rewritten) == 0 && len(source) != 0 {
			t.Fatalf("empty output for non-empty valid stylesheet")
		}
	})
}
