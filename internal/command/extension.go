package command

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/extension"
)

type extensionFile struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

type extensionSignature struct {
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"keyId"`
	PublicKey string `json:"publicKey"`
}

type extensionPackReport struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	SizeBytes int    `json:"sizeBytes"`
	Files     int    `json:"files"`
	Path      string `json:"path"`
}

type extensionInspectReport struct {
	Digest    string              `json:"digest"`
	SizeBytes int                 `json:"sizeBytes"`
	Files     []extensionFile     `json:"files"`
	Signature *extensionSignature `json:"signature,omitempty"`
	Manifest  *extension.Manifest `json:"manifest"`
}

type extensionVerifyReport struct {
	Valid     bool   `json:"valid"`
	Digest    string `json:"digest"`
	ID        string `json:"id"`
	Version   string `json:"version"`
	Signed    bool   `json:"signed"`
	KeyID     string `json:"keyId,omitempty"`
	Trusted   bool   `json:"trusted"`
	Signature string `json:"signature,omitempty"`
}

type extensionSignReport struct {
	Digest   string `json:"digest"`
	KeyID    string `json:"keyId"`
	Path     string `json:"path"`
	SignedBy string `json:"signedBy"`
}

type extensionKeygenReport struct {
	KeyID          string `json:"keyId"`
	PublicKey      string `json:"publicKey"`
	PrivateKeyFile string `json:"privateKeyFile"`
	PublicKeyFile  string `json:"publicKeyFile,omitempty"`
}

const extensionKeyLimit = 64 << 10

func (cli *console) extension() *cobra.Command {
	status, enable, disable := cli.extensionState()

	command := group("extension",
		"Scaffold, build, inspect, verify, and sign extension packages, and manage installed packages and themes.",
		cli.extensionNew(), cli.extensionPack(), cli.extensionInspect(), cli.extensionVerify(), cli.extensionSign(), cli.extensionKeygen(),
		cli.extensionInstall(), cli.extensionList(), cli.extensionShow(), cli.extensionRemove(),
		cli.extensionPublisherKeys(), cli.extensionThemes(), status, enable, disable,
	)

	command.Aliases = []string{"extensions"}

	return command
}

func (cli *console) extensionPack() *cobra.Command {
	var target string

	cmd := leaf("pack <directory>",
		"Pack a theme or plugin directory into a deterministic .vrpkg archive.", 1,
		func(_ context.Context, arguments []string) error {
			files, err := collectPackageFiles(arguments[0])

			if err != nil {
				return usage(err.Error())
			}

			manifest, err := manifestFromFiles(files)

			if err != nil {
				return usage(err.Error())
			}

			archive, err := extension.BuildArchive(files)

			if err != nil {
				return usage(err.Error())
			}

			path := target

			if path == "" {
				path = strings.ReplaceAll(manifest.ID, "/", "-") + "-" + manifest.Version + ".vrpkg"
			}

			if path == "-" {
				if _, err := cli.streams.Output.Write(archive); err != nil {
					return fmt.Errorf("write archive: %w", err)
				}

				return nil
			}

			if err := os.WriteFile(path, archive, 0o644); err != nil {
				return usage("Could not write the archive: " + err.Error())
			}

			report := extensionPackReport{
				ID: manifest.ID, Version: manifest.Version, Digest: extension.ArchiveDigest(archive),
				SizeBytes: len(archive), Files: len(files), Path: path,
			}

			return presentExtension(cli, report,
				[]string{"ID", "VERSION", "DIGEST", "BYTES", "FILES", "PATH"},
				[][]string{{report.ID, report.Version, report.Digest, number(report.SizeBytes), number(report.Files), report.Path}},
				report.Digest)
		})

	cmd.Flags().StringVarP(&target, "file", "f", "", "archive to write, - for standard output (default <publisher>-<name>-<version>.vrpkg)")

	return cmd
}

func (cli *console) extensionInspect() *cobra.Command {
	return leaf("inspect <file>", "Show the manifest, files, and signature of a .vrpkg archive.", 1,
		func(_ context.Context, arguments []string) error {
			content, err := readExtensionFile(arguments[0], extension.MaxArchiveBytes)

			if err != nil {
				return err
			}

			archive, err := extension.OpenArchive(content)

			if err != nil {
				return usage(err.Error())
			}

			report := extensionInspectReport{
				Digest: archive.Digest, SizeBytes: archive.SizeBytes, Manifest: archive.Manifest,
				Files: make([]extensionFile, len(archive.Files)),
			}

			for index, file := range archive.Files {
				report.Files[index] = extensionFile{Path: file.Path, Bytes: len(file.Data)}
			}

			if archive.Signature != nil {
				report.Signature = &extensionSignature{
					Algorithm: archive.Signature.Algorithm, KeyID: archive.Signature.KeyID,
					PublicKey: archive.Signature.PublicKey,
				}
			}

			manifest := archive.Manifest
			rows := [][]string{
				{"id", manifest.ID},
				{"version", manifest.Version},
				{"kind", string(manifest.Kind)},
				{"name", manifest.Name},
				{"api", manifest.API},
				{"runtime", manifest.Runtime},
				{"digest", archive.Digest},
				{"bytes", number(archive.SizeBytes)},
				{"files", number(len(archive.Files))},
			}

			if report.Signature != nil {
				rows = append(rows, []string{"signature key", report.Signature.KeyID})
			} else {
				rows = append(rows, []string{"signature", "unsigned"})
			}

			return presentExtension(cli, report, []string{"FIELD", "VALUE"}, rows, archive.Digest)
		})
}

func (cli *console) extensionVerify() *cobra.Command {
	var keyPath string
	var requireSignature bool

	cmd := leaf("verify <file>", "Verify a .vrpkg archive without a server.", 1,
		func(_ context.Context, arguments []string) error {
			content, err := readExtensionFile(arguments[0], extension.MaxArchiveBytes)

			if err != nil {
				return err
			}

			archive, err := extension.OpenArchive(content)

			if err != nil {
				return usage(err.Error())
			}

			report := extensionVerifyReport{
				Valid: true, Digest: archive.Digest, ID: archive.Manifest.ID,
				Version: archive.Manifest.Version, Signed: archive.Signature != nil,
			}

			if archive.Signature != nil {
				report.KeyID = archive.Signature.KeyID
				report.Signature = archive.Signature.Signature
			}

			if keyPath != "" {
				keyContent, err := readExtensionFile(keyPath, extensionKeyLimit)

				if err != nil {
					return err
				}

				public, err := extension.ParsePublicKey(keyContent)

				if err != nil {
					return usage(err.Error())
				}

				if err := extension.VerifyTrusted(archive, public); err != nil {
					return usage(err.Error())
				}

				report.Trusted = true
			}

			if requireSignature && !report.Signed {
				return usage("The package is not signed.")
			}

			signed := "no"
			if report.Signed {
				signed = "yes"
			}

			trusted := "no"

			if report.Trusted {
				trusted = "yes"
			}

			rows := [][]string{
				{"valid", "yes"},
				{"id", report.ID},
				{"version", report.Version},
				{"digest", report.Digest},
				{"signed", signed},
				{"trusted", trusted},
			}

			if report.KeyID != "" {
				rows = append(rows, []string{"key id", report.KeyID})
			}

			return presentExtension(cli, report, []string{"FIELD", "VALUE"}, rows, report.Digest)
		})

	cmd.Flags().StringVar(&keyPath, "key", "", "trusted publisher public key file to require and verify")
	cmd.Flags().BoolVar(&requireSignature, "require-signature", false, "refuse an unsigned package")

	return cmd
}

func (cli *console) extensionSign() *cobra.Command {
	var keyPath, outputPath string

	cmd := leaf("sign <file> --key <file>", "Sign a .vrpkg archive with an Ed25519 private key.", 1,
		func(_ context.Context, arguments []string) error {
			if keyPath == "" {
				return usage("Name the private key file with --key.")
			}

			content, err := readExtensionFile(arguments[0], extension.MaxArchiveBytes)

			if err != nil {
				return err
			}

			keyContent, err := readExtensionFile(keyPath, extensionKeyLimit)

			if err != nil {
				return err
			}

			private, err := extension.ParsePrivateKey(keyContent)

			if err != nil {
				return usage(err.Error())
			}

			signed, err := extension.SignArchive(content, private)

			if err != nil {
				return usage(err.Error())
			}

			target := outputPath

			if target == "" {
				target = arguments[0]
			}

			if err := os.WriteFile(target, signed, 0o644); err != nil {
				return usage("Could not write the signed archive: " + err.Error())
			}

			public := private.Public().(ed25519.PublicKey)
			report := extensionSignReport{
				Digest: extension.ArchiveDigest(signed), KeyID: extension.KeyID(public),
				Path: target, SignedBy: base64.StdEncoding.EncodeToString(public),
			}

			return presentExtension(cli, report,
				[]string{"DIGEST", "KEY ID", "PATH"},
				[][]string{{report.Digest, report.KeyID, report.Path}},
				report.Digest)
		})

	cmd.Flags().StringVar(&keyPath, "key", "", "Ed25519 private key file")
	cmd.Flags().StringVar(&outputPath, "output-file", "", "signed archive to write (default the input file)")

	return cmd
}

func (cli *console) extensionKeygen() *cobra.Command {
	var privatePath, publicPath string

	cmd := leaf("keygen", "Generate an Ed25519 publisher key pair. The private key is only written to a file.", 0,
		func(_ context.Context, _ []string) error {
			public, private, err := extension.GenerateKeyPair()

			if err != nil {
				return err
			}

			privatePEM, err := extension.EncodePrivateKey(private)

			if err != nil {
				return err
			}

			publicPEM, err := extension.EncodePublicKey(public)

			if err != nil {
				return err
			}

			privateFile, err := os.OpenFile(privatePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)

			if err != nil {
				return usage("Could not create the private key file: " + err.Error())
			}

			_, writeErr := privateFile.Write(privatePEM)
			closeErr := privateFile.Close()

			if writeErr != nil {
				_ = os.Remove(privatePath)

				return usage("Could not write the private key file: " + writeErr.Error())
			}

			if closeErr != nil {
				_ = os.Remove(privatePath)

				return usage("Could not close the private key file: " + closeErr.Error())
			}

			if publicPath != "" {
				publicFile, err := os.OpenFile(publicPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)

				if err != nil {
					return usage("Could not create the public key file: " + err.Error())
				}

				_, writeErr := publicFile.Write(publicPEM)
				closeErr := publicFile.Close()

				if writeErr != nil {
					_ = os.Remove(publicPath)

					return usage("Could not write the public key file: " + writeErr.Error())
				}

				if closeErr != nil {
					_ = os.Remove(publicPath)

					return usage("Could not close the public key file: " + closeErr.Error())
				}
			}

			report := extensionKeygenReport{
				KeyID: extension.KeyID(public), PublicKey: string(publicPEM),
				PrivateKeyFile: privatePath, PublicKeyFile: publicPath,
			}

			rows := [][]string{
				{"key id", report.KeyID},
				{"public key", strings.TrimSpace(report.PublicKey)},
				{"private key file", report.PrivateKeyFile},
			}

			if report.PublicKeyFile != "" {
				rows = append(rows, []string{"public key file", report.PublicKeyFile})
			}

			return presentExtension(cli, report, []string{"FIELD", "VALUE"}, rows, report.KeyID)
		})

	cmd.Flags().StringVar(&privatePath, "private-key", "extension.key", "new file for the private key; it must not already exist")
	cmd.Flags().StringVar(&publicPath, "public-key", "", "optional new file for the public key")

	return cmd
}

func presentExtension[T any](cli *console, value T, titles []string, rows [][]string, name string) error {
	raw, err := encode(value)

	if err != nil {
		return err
	}

	if done, err := cli.structured(raw); done {
		return err
	}

	if cli.flags.format == formatName {
		_, err := fmt.Fprintln(cli.streams.Output, printable(name))

		return err
	}

	return cli.table(cli.streams.Output, titles, rows)
}

func readExtensionFile(path string, limit int) ([]byte, error) {
	file, err := os.Open(path)

	if err != nil {
		return nil, usage(err.Error())
	}

	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))

	if err != nil {
		return nil, usage("Could not read " + path + ": " + err.Error())
	}

	if len(content) > limit {
		return nil, usage(path + " is larger than the allowed limit.")
	}

	return content, nil
}

func collectPackageFiles(directory string) ([]extension.File, error) {
	info, err := os.Stat(directory)

	if err != nil {
		return nil, fmt.Errorf("could not read the package directory: %w", err)
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", directory)
	}

	var files []extension.File

	walkErr := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if entry.IsDir() {
			return nil
		}

		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link; packages contain regular files only", path)
		}

		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}

		relative, err := filepath.Rel(directory, path)

		if err != nil {
			return err
		}

		fileInfo, err := entry.Info()

		if err != nil {
			return err
		}

		if fileInfo.Size() > extension.MaxExpandedBytes {
			return fmt.Errorf("%s is larger than %d MiB", path, extension.MaxExpandedBytes>>20)
		}

		content, err := os.ReadFile(path)

		if err != nil {
			return err
		}

		files = append(files, extension.File{Path: filepath.ToSlash(relative), Data: content})

		return nil
	})

	if walkErr != nil {
		return nil, walkErr
	}

	if len(files) == 0 {
		return nil, errors.New("the package directory is empty")
	}

	return files, nil
}

func manifestFromFiles(files []extension.File) (*extension.Manifest, error) {
	for _, file := range files {
		if file.Path == extension.ManifestPath {
			return extension.DecodeManifest(file.Data)
		}
	}

	return nil, &extension.ValidationError{Problems: []extension.Problem{{Path: "/manifest.json", Message: "is required at the package root"}}}
}
