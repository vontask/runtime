package imports

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
)

// reference hashes as DVC 2 does: whole pieces of 1 MiB, each converted on its own.
func reference(content []byte) string {
	sum := md5.New()

	for len(content) > 0 {
		piece := content[:min(len(content), 1<<20)]
		content = content[len(piece):]

		sum.Write(bytes.ReplaceAll(piece, []byte("\r\n"), []byte("\n")))
	}

	return hex.EncodeToString(sum.Sum(nil))
}

func TestDigestConvertsLikeDVC(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	long := make([]byte, 5<<19)

	for index := range long {
		long[index] = "\r\nab"[random.IntN(4)]
	}

	// The pair that two pieces share stays as it is.
	copy(long[1<<20-1:], "\r\n")

	for name, content := range map[string][]byte{
		"plain": []byte("a\nb\n"), "pairs": []byte("a\r\nb\r\n"), "lone": []byte("\ra\r\r\nb\r"), "return": []byte("\r"),
		"long": long,
	} {
		t.Run(name, func(t *testing.T) {
			digest := newDigest(true)
			remaining := content

			for len(remaining) > 0 {
				count := min(len(remaining), 1+random.IntN(1<<17))

				_, _ = digest.Write(remaining[:count])

				remaining = remaining[count:]

				// Continuing from a saved state must not differ.
				state, format, err := digest.save()

				if err != nil {
					t.Fatal(err)
				}

				digest = restore(true, state, format, digest.offset)

				if digest == nil {
					t.Fatal("the state was not accepted")
				}
			}

			if equal, _ := digest.matches(reference(content)); !equal {
				t.Error("the converted digest differs")
			}

			sum := md5.Sum(content)

			if equal, converted := digest.matches(hex.EncodeToString(sum[:])); !equal || converted {
				t.Error("the plain digest differs")
			}
		})
	}

	strict := newDigest(false)

	_, _ = strict.Write([]byte("a\r\n"))

	if equal, _ := strict.matches(reference([]byte("a\r\n"))); equal {
		t.Error("a pointer of DVC 3 was converted")
	}

	if restore(false, []byte("nonsense"), formatPlain, 1) != nil || restore(false, nil, "other", 1) != nil {
		t.Error("an unknown state was accepted")
	}
}

func TestPathsStayInside(t *testing.T) {
	for _, name := range []string{"a", "a/b.jar", "ä/..b", "a b/c"} {
		if !contained(name) {
			t.Errorf("%q was refused", name)
		}
	}

	for _, name := range []string{
		"", "/a", "../a", "a/../b", "a/..", "a//b", "./a", "a/", "C:/a", "c:a", `a\..\b`, "a\x00", "a\nb", "\xff",
		strings.Repeat("a", 1025),
	} {
		if contained(name) {
			t.Errorf("%q was accepted", name)
		}
	}
}

func TestTitlesAreValidNames(t *testing.T) {
	if name := title("world/region/r.0.0.mca", false); name != "world-region-r.0.0.mca" {
		t.Errorf("name = %s", name)
	}

	seen := map[string]bool{}

	for _, name := range []string{
		"plugin (1).jar", "plugin [1].jar", ".hidden", "...", "ü", strings.Repeat("a", 200) + ".jar",
		strings.Repeat("a", 201) + ".jar", "a." + strings.Repeat("b", 120),
	} {
		made := title(name, false)

		if len(made) > 100 || unsuitable.MatchString(made) || strings.ContainsAny(made[:1], "._-") || seen[made] {
			t.Errorf("%q became %q", name, made)
		}

		seen[made] = true
	}

	if title("a-b", true) == title("a/b", true) {
		t.Error("two paths share a distinct name")
	}
}

func TestListsAreChecked(t *testing.T) {
	digest := strings.Repeat("0", 32)

	list := func(paths ...string) []byte {
		var members []member

		for _, path := range paths {
			members = append(members, member{Digest: digest, Path: path})
		}

		content, _ := json.Marshal(members)

		return content
	}

	if found, err := parse(list("a", "b/c"), 2); err != nil || len(found) != 2 || found[1].Path != "b/c" {
		t.Errorf("found %v, %v", found, err)
	}

	for name, test := range map[string]struct {
		content []byte
		want    error
	}{
		"object":    {[]byte(`{"md5":"a"}`), codeDirectory},
		"cut":       {list("a")[:20], codeDirectory},
		"open":      {bytes.TrimSuffix(list("a"), []byte("]")), codeDirectory},
		"digest":    {[]byte(`[{"md5":"../../secret","relpath":"a"}]`), codeDirectory},
		"nested":    {[]byte(`[{"md5":"` + digest + `.dir","relpath":"a"}]`), codeDirectory},
		"repeated":  {list("a", "a"), codeDirectory},
		"absolute":  {list("/etc/passwd"), errUnsafe},
		"traversal": {list("a", "../b"), errUnsafe},
		"many":      {list("a", "b", "c"), errCrowded},
	} {
		if _, err := parse(test.content, 2); !errors.Is(err, test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	if locate("ab"+digest[2:], true, false) != "files/md5/ab/"+digest[2:]+".dir" || locate(digest, false, true) != "00/"+digest[2:] {
		t.Error("a key has the wrong shape")
	}

}
