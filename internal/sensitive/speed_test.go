package sensitive

import (
	"strings"
	"testing"
)

// BenchmarkInspect uses files at the limit of what discovery collects.
func BenchmarkInspect(b *testing.B) {
	for name, line := range map[string]string{
		"prose": "ab c\n", "settings": "name: value\n", "harmless names": "password-min: 8\n",
	} {
		content := []byte(strings.Repeat(line, (64<<10)/len(line)))
		detector := NewDetector(nil)

		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(content)))

			for b.Loop() {
				detector.Inspect("notes.txt", content)
			}
		})
	}
}
