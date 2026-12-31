package delivery

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// StreamOutput is the stream setting that writes to standard output.
const StreamOutput = "stdout"

// appendStream writes a batch to standard output or to the end of a file. The file is opened for each batch, so that an
// external tool can rotate it.
func appendStream(target string, content []byte) error {
	if target == StreamOutput {
		if _, err := os.Stdout.Write(content); err != nil {
			return fmt.Errorf("write audit stream: %w", err)
		}

		return nil
	}

	file, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)

	if err != nil {
		return fmt.Errorf("open audit stream: %w", err)
	}

	torn, err := isTorn(file)

	if err == nil && torn {
		// A crash left half a line. Ending it keeps the damage out of the next one, and the batch is written again.
		content = append([]byte{'\n'}, content...)
	}

	if err == nil {
		_, err = file.Write(content)
	}

	if err == nil {
		err = file.Sync()
	}

	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write audit stream: %w", err)
	}

	return nil
}

func isTorn(file *os.File) (bool, error) {
	var last [1]byte

	size, err := file.Seek(0, io.SeekEnd)

	if err != nil || size == 0 {
		return false, err
	}

	if _, err := file.ReadAt(last[:], size-1); err != nil {
		return false, err
	}

	return last[0] != '\n', nil
}
