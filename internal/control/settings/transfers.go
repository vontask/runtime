package settings

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/control/transfers"
)

func loadTransfers(lookup func(string) string) (transfers.Limits, sessions.Archives, []error) {
	limits := transfers.Defaults()
	archives := sessions.Archives{Entries: 50_000, Bytes: 16 << 30}

	var problems []error

	read := func(name string, highest int64, store func(number int64)) {
		text := lookup(name)

		if text == "" {
			return
		}

		number, err := strconv.ParseInt(text, 10, 64)

		if err != nil || number < 1 || number > highest {
			problems = append(problems, fmt.Errorf("%s must be a number from 1 to %d", name, highest))

			return
		}

		store(number)
	}

	const unlimited = 1<<63 - 1

	read("RUNTIME_TRANSFER_LIMIT_BYTES", unlimited, func(number int64) { limits.Size = number })
	read("RUNTIME_TRANSFER_PART_BYTES", transfers.PartLimit, func(number int64) { limits.Part = number })
	read("RUNTIME_TRANSFER_REQUEST_BYTES", unlimited, func(number int64) { limits.Request = number })
	read("RUNTIME_TRANSFER_RATE_BYTES", 1<<40, func(number int64) { limits.Rate = number })
	read("RUNTIME_TRANSFER_PARTS", 64, func(number int64) { limits.Parts = int(number) })
	read("RUNTIME_TRANSFER_SLOTS", 10_000, func(number int64) { limits.Slots = int(number) })
	read("RUNTIME_TRANSFER_WORKSPACE", 1_000_000, func(number int64) { limits.Workspace = int(number) })

	read("RUNTIME_ARCHIVE_ENTRIES", 10_000_000, func(number int64) { archives.Entries = int(number) })
	read("RUNTIME_ARCHIVE_BYTES", unlimited, func(number int64) { archives.Bytes = number })

	// Some stores refuse a smaller part before the last one.
	const least = 5 << 20

	if limits.Part < least {
		problems = append(problems, fmt.Errorf("RUNTIME_TRANSFER_PART_BYTES must be at least %d", least))
	}

	if limits.Request != 0 && limits.Request < least {
		problems = append(problems, fmt.Errorf("RUNTIME_TRANSFER_REQUEST_BYTES must be at least %d", least))
	}

	if text := lookup("RUNTIME_TRANSFER_ROUTES"); text != "" {
		limits.Direct, limits.Storage = false, false

		for name := range strings.SplitSeq(text, ",") {
			switch strings.TrimSpace(name) {
			case "direct":
				limits.Direct = true
			case "storage":
				limits.Storage = true
			case "relay":
			default:
				problems = append(problems, errors.New("RUNTIME_TRANSFER_ROUTES must list direct, storage, or relay"))
			}
		}
	}

	if text := lookup("RUNTIME_TRANSFER_EXPIRY"); text != "" {
		expiry, err := time.ParseDuration(text)

		if err != nil || expiry < 10*time.Minute || expiry > 30*24*time.Hour {
			problems = append(problems, errors.New("RUNTIME_TRANSFER_EXPIRY must be a time from 10m to 720h, such as 24h"))
		}

		limits.Expiry = expiry
	}

	return limits, archives, problems
}
