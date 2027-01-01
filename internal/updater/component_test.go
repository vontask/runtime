package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/update"
)

// nature is a file beside a program of these tests. It makes copies of one program behave as different versions.
type nature struct {
	Version string

	// Level is the newest migration that the version contains.
	Level int

	// Trouble is what goes wrong, or empty.
	Trouble string
}

const (
	natureName = "nature.json"

	variableDatabase = "UPDATER_TEST_DATABASE"
)

// TestMain lets the test program act as the component that an updater replaces.
func TestMain(m *testing.M) {
	executable, err := os.Executable()

	if err == nil {
		content, err := os.ReadFile(filepath.Join(filepath.Dir(executable), natureName))

		if err == nil {
			var own nature

			if err := json.Unmarshal(content, &own); err != nil {
				panic(err)
			}

			if err := own.act(os.Args[1:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}

			os.Exit(0)
		}
	}

	os.Exit(m.Run())
}

// store is a database that consists of one number in a file.
type store string

func (store store) read() int {
	content, err := os.ReadFile(string(store))

	if err != nil {
		panic(err)
	}

	var level int

	if _, err := fmt.Sscan(string(content), &level); err != nil {
		panic(err)
	}

	return level
}

func (store store) write(level int) error {
	return os.WriteFile(string(store), fmt.Append(nil, level), 0o600)
}

func (own nature) act(arguments []string) error {
	database := store(os.Getenv(variableDatabase))

	switch strings.Join(arguments[:min(len(arguments), 2)], " ") {
	case "version":
		fmt.Println(own.Version)

		return nil
	case "update inspect":
		fmt.Printf(`{"pending":%d}`, max(own.Level-database.read(), 0))

		return nil
	case "update copy":
		if own.Trouble == "copy" {
			return errors.New("the disk is full")
		}

		return store(string(database) + "." + arguments[2]).write(database.read())
	case "update migrate":
		if own.Trouble == "migration" {
			// The first of two migrations has been applied when the second one fails.
			_ = database.write(own.Level - 1)

			return errors.New("a migration failed")
		}

		return database.write(own.Level)
	case "update restore":
		kept := store(string(database) + "." + arguments[2])

		if _, err := os.Stat(string(kept)); errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return os.Rename(string(kept), string(database))
	case "update discard":
		return os.RemoveAll(string(database) + "." + arguments[2])
	}

	return own.serve(database)
}

func (own nature) serve(database store) error {
	ctx, stop := update.Supervise(context.Background())

	defer stop()

	mailbox := update.NewMailbox(os.Getenv(update.DirectoryVariable))

	if level := database.read(); level > own.Level {
		note := fmt.Sprintf("%s refused schema %d\n", own.Version, level)

		return errors.Join(own.log(database, note), errors.New("schema_newer"))
	}

	status, err := mailbox.Status()

	if err != nil {
		return err
	}

	trial, err := mailbox.Trial(own.Version)

	if err != nil {
		return err
	}

	if trial != nil {
		switch own.Trouble {
		case "crash":
			return errors.New("the new version has a fault")
		case "unhealthy":
			problem := update.Answer{ID: trial.ID, Version: own.Version, Problem: "The dashboard is missing."}

			if err := mailbox.Respond(problem); err != nil {
				return err
			}

			<-ctx.Done()

			return nil
		}

		if err := mailbox.Respond(update.Answer{ID: trial.ID, Version: own.Version, Healthy: true}); err != nil {
			return err
		}

		for {
			if current, err := mailbox.Trial(own.Version); err == nil && current == nil {
				break
			}

			if !wait(ctx, 20*time.Millisecond) {
				return nil
			}
		}
	} else if last := status.Replacement; last != nil {
		if err := mailbox.Respond(update.Answer{ID: last.ID, Version: own.Version, Healthy: true}); err != nil {
			return err
		}
	}

	if err := own.log(database, fmt.Sprintf("%s served schema %d\n", own.Version, database.read())); err != nil {
		return err
	}

	<-ctx.Done()

	return own.log(database, own.Version+" stopped\n")
}

func (own nature) log(database store, line string) error {
	file, err := os.OpenFile(string(database)+".log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	_, err = file.WriteString(line)

	return errors.Join(err, file.Close())
}
