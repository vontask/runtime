package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/release"
)

const (
	accountFile = "/etc/passwd"

	// maximumAccounts is far above the size of any image's list of users.
	maximumAccounts = 1 << 20
)

// introduce adds the user of the workload to the container's list of users when the image does not know it. Without an
// entry, programs that ask for the name or home of their own user fail, as Node.js and OpenSSH do.
func (docker *Docker) introduce(ctx context.Context, id string, workload release.Workload) error {
	if workload.User == "" || workload.Mount == "" {
		return nil
	}

	result, err := docker.engine.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: accountFile})

	if errdefs.IsNotFound(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("read the image's users: %w", err)
	}

	defer result.Content.Close()

	archive := tar.NewReader(result.Content)
	header, err := archive.Next()

	if err != nil {
		return fmt.Errorf("read the image's users: %w", err)
	}

	// A link leads to a file that the image manages in its own way.
	if header.Typeflag != tar.TypeReg || header.Size > maximumAccounts {
		return nil
	}

	accounts, err := io.ReadAll(archive)

	if err != nil {
		return fmt.Errorf("read the image's users: %w", err)
	}

	entry := describeUser(string(accounts), workload.User, workload.Mount)

	if entry == "" {
		return nil
	}

	var packed bytes.Buffer

	writer := tar.NewWriter(&packed)
	accounts = append([]byte(entry), accounts...)
	written := tar.Header{
		Typeflag: tar.TypeReg, Name: header.Name, Mode: header.Mode, Uid: header.Uid, Gid: header.Gid,
		ModTime: header.ModTime, Size: int64(len(accounts)),
	}

	if err := writer.WriteHeader(&written); err != nil {
		return fmt.Errorf("describe the workload's user: %w", err)
	}

	_, err = writer.Write(accounts)

	if err := errors.Join(err, writer.Close()); err != nil {
		return fmt.Errorf("describe the workload's user: %w", err)
	}

	options := client.CopyToContainerOptions{DestinationPath: "/etc", Content: &packed}

	if _, err := docker.engine.CopyToContainer(ctx, id, options); err != nil {
		return fmt.Errorf("add the workload's user: %w", err)
	}

	return nil
}

// describeUser returns the line that the list of users lacks, or nothing if it has the user. The line comes first,
// because an image may already call a user with another number container, and the first entry with a name counts.
func describeUser(accounts, user, home string) string {
	number, group, _ := strings.Cut(user, ":")

	if group == "" {
		// The engine gives an unknown user without a group this one.
		group = "0"
	}

	for line := range strings.Lines(accounts) {
		if fields := strings.Split(line, ":"); len(fields) > 2 && fields[2] == number {
			return ""
		}
	}

	return fmt.Sprintf("container:x:%s:%s::%s:/bin/sh\n", number, group, home)
}
