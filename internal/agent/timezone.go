package agent

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	// The machine may have no time zone database of its own.
	_ "time/tzdata"
)

// detectTimezone returns the name of the machine's time zone, or UTC when it cannot be found. Root is where the files
// of the machine begin.
func detectTimezone(root string) string {
	candidates := []string{strings.TrimPrefix(os.Getenv("TZ"), ":")}

	if content, err := os.ReadFile(filepath.Join(root, "etc", "timezone")); err == nil {
		candidates = append(candidates, strings.TrimSpace(string(content)))
	}

	if target, err := os.Readlink(filepath.Join(root, "etc", "localtime")); err == nil {
		if _, name, found := strings.Cut(filepath.ToSlash(target), "zoneinfo/"); found {
			candidates = append(candidates, name)
		}
	}

	for _, name := range candidates {
		// Go reads Local as the zone of this process, which no other program knows by that name.
		if name == "" || name == "Local" {
			continue
		}

		if _, err := time.LoadLocation(name); err == nil {
			return name
		}
	}

	return "UTC"
}
