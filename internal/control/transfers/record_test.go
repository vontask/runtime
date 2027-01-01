package transfers

import "testing"

func TestPartSizeKeepsBothLimits(t *testing.T) {
	limits := Defaults()
	limits.Request = 100_000_000

	if part, fits := limits.ChoosePart(1 << 30); part != 16<<20 || !fits {
		t.Errorf("a small file got parts of %d, fits %t", part, fits)
	}

	limits.Part = 256 << 20

	if part, fits := limits.ChoosePart(1 << 30); part != 95<<20 || !fits {
		t.Errorf("a large preference got parts of %d, fits %t", part, fits)
	}

	if _, fits := limits.ChoosePart(partCount*(95<<20) + 1); fits {
		t.Error("a file beyond both limits fits")
	}
}
