package identity

import (
	"testing"
	"time"
)

// The vectors are those of RFC 6238, appendix B, shortened to six digits.
func TestCodesFollowTheStandard(t *testing.T) {
	key := []byte("12345678901234567890")

	for moment, code := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037",
		20000000000: "353130",
	} {
		if generated := generate(key, moment/stepSeconds); generated != code {
			t.Errorf("at %d: %s, want %s", moment, generated, code)
		}
	}
}

func TestCodesAreAcceptedOneStepEitherWay(t *testing.T) {
	secret := base.EncodeToString([]byte("12345678901234567890"))

	for moment, want := range map[int64]int64{
		1111111111 - 60: 0, 1111111111 - 30: 37037037, 1111111111: 37037037, 1111111111 + 30: 37037037,
		1111111111 + 60: 0,
	} {
		step, err := match(secret, "050471", time.Unix(moment, 0))

		if err != nil || step != want {
			t.Errorf("at %d: step %d, want %d: %v", moment, step, want, err)
		}
	}
}
