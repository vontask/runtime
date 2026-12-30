package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

const stopGrace = 10 * time.Second

var errFinished = errors.New("status 0")

// console interleaves the output of several processes line by line, on the terminal and in the development log.
type console struct {
	mutex    sync.Mutex
	terminal io.Writer
	record   io.Writer
}

type launch struct {
	name        string
	program     string
	directory   string
	arguments   []string
	environment []string
}

type process struct {
	command *exec.Cmd
	done    chan struct{}
}

func (c *console) pipe(name string) (*io.PipeWriter, <-chan struct{}) {
	reader, writer := io.Pipe()
	drained := make(chan struct{})

	go func() {
		defer close(drained)

		lines := bufio.NewReader(reader)

		for {
			line, err := lines.ReadString('\n')

			if line != "" {
				c.write(name, line)
			}

			if err != nil {
				return
			}
		}
	}()

	return writer, drained
}

func (c *console) write(name, line string) {
	c.mutex.Lock()

	defer c.mutex.Unlock()

	if line[len(line)-1] != '\n' {
		line += "\n"
	}

	formatted := fmt.Sprintf("%-9s | %s", name, line)

	_, _ = io.WriteString(c.terminal, formatted)
	_, _ = io.WriteString(c.record, formatted)
}

func execute(ctx context.Context, output *console, name, program string, arguments ...string) error {
	writer, drained := output.pipe(name)
	command := exec.CommandContext(ctx, program, arguments...)

	command.Stdout = writer
	command.Stderr = writer

	err := command.Run()

	_ = writer.Close()

	<-drained

	if err != nil {
		return fmt.Errorf("%s %v: %w", program, arguments, err)
	}

	return nil
}

// spawn starts a long-running process and reports to exited when it ends for any reason.
func spawn(output *console, plan launch, exited chan<- error) (*process, error) {
	writer, drained := output.pipe(plan.name)
	command := exec.Command(plan.program, plan.arguments...)

	command.Dir = plan.directory
	command.Env = append(os.Environ(), plan.environment...)
	command.Stdout = writer
	command.Stderr = writer
	command.WaitDelay = stopGrace

	detach(command)

	if err := command.Start(); err != nil {
		_ = writer.Close()

		return nil, err
	}

	started := &process{command: command, done: make(chan struct{})}

	go func() {
		err := command.Wait()

		_ = writer.Close()

		<-drained

		close(started.done)

		exited <- fmt.Errorf("%s exited: %w", plan.name, cmp.Or(err, errFinished))
	}()

	return started, nil
}

func (p *process) stop() {
	select {
	case <-p.done:
		return
	default:
	}

	interrupt(p.command)

	select {
	case <-p.done:
	case <-time.After(stopGrace):
		kill(p.command)
		<-p.done
	}
}
