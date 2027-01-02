package command_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEveryOperationMatchesContract(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		// The smallest transfer never ends. The tests of transfers have a server that lets them.
		if received.route.Operation.OperationID == "beginFileTransfer" {
			return refusal(http.StatusConflict, "transfer_unsupported", "The agent cannot take part.")
		}

		// The smallest preview has a blocker, which stops the command.
		if received.route.Operation.OperationID == "previewVariableConversion" {
			return reply{body: map[string]any{
				"to": "plaintext", "baseRevision": 1, "items": []any{}, "violations": []any{}, "confirmation": "issued",
			}}
		}

		// The smallest job has not ended, and the command would wait for it.
		if received.route.Operation.OperationID == "startFileJob" {
			return reply{status: http.StatusAccepted, body: fileJob("succeeded")}
		}

		if received.route.Operation.OperationID == "getFileJob" {
			return reply{body: fileJob("succeeded")}
		}

		// The smallest test of an import profile failed, which the exit code tells.
		if received.route.Operation.OperationID == "testImportProfile" {
			return reply{body: map[string]any{"passed": true, "steps": []any{}}}
		}

		return automatic(received)
	})

	run := stub.session(test)

	id := firstID

	commands := [][]string{
		{"version"}, {"setup", "status"}, {"me"},
		{"workspace", "list"}, {"workspace", "get"}, {"workspace", "create", "studio"},
		{"workspace", "update", "--name", "Studio"},
		{"member", "list"}, {"member", "add", "ada@example.com"}, {"member", "remove", id},
		{"grant", "list", "--scope", id}, {"grant", "create", "--role", "viewer", "--scope", id, "--member", id},
		{"grant", "create", "--role", id, "--scope", id, "--api-token", id}, {"grant", "delete", id},
		{"role", "list"}, {"role", "create", "deployer", "--permission", "config.read,deployment.create"},
		{"role", "update", id, "--version", "1", "--permission", "config.read"}, {"role", "delete", id},
		{"group-mapping", "list"}, {"group-mapping", "delete", id},
		{"group-mapping", "create", "--provider", id, "--group", "staff", "--role", "viewer", "--scope", id, "--env", id},
		{"identity-provider", "list"}, {"identity-provider", "delete", id},
		{"identity-provider", "create", "Directory", "--issuer", "https://id.example.com", "--client-id", "runtime",
			"--client-secret-file", "-", "--scope", "groups", "--groups-claim", "groups", "--provision"},
		{"identity-provider", "update", id, "--enabled=false"},
		{"user", "list", "--email", "ada@example.com"}, {"user", "reset", id, "--clear-second-factors"},
		{"account", "security"}, {"account", "remove-factor", id}, {"account", "unlink", id},
		{"account", "recovery-codes"}, {"account", "ssh-keys"},
		{"account", "add-ssh-key", "laptop", "-f", "-"}, {"account", "remove-ssh-key", id},
		{"token", "list"}, {"token", "create", "ci", "--expires-in", "1h", "--network", "192.0.2.0/24"},
		{"token", "revoke", id},
		{"environment", "list", "--archived"}, {"environment", "create", "preview"},
		{"environment", "update", id, "--archive"},
		{"scope", "list", "--tree"}, {"scope", "get", id}, {"scope", "create", "sample/lobby", "--kind", "group"},
		{"scope", "update", id, "--slug", "hub"}, {"application", "list"},
		{"scope", "preview", id, "--parent", id}, {"scope", "diff", id, "--parent", id, "--app", id, "--env", id},
		{"scope", "move", id, otherID}, {"scope", "move", id, otherID, "--preview"}, {"scope", "groups", id},
		{"scope", "archive", id, "--retire-instances"}, {"scope", "archive", id, "--preview"},
		{"scope", "restore", id, "--allow-violations"}, {"scope", "delete", id, "--confirm", "sample/lobby"},
		{"group", "create", "sample/asia"}, {"group", "get", id},
		{"group", "members", id, "--home"}, {"group", "members", id, "--included", "--search", "lobby"},
		{"group", "instances", id, "--included"}, {"group", "explain", id, otherID},
		{"group", "include", id, "--scope", otherID, "--env", id, "--instance", id, "--approve-app", id},
		{"group", "include", id, "--instance", id, "--approve-instance", id, "--preview"},
		{"group", "remove", id, "--scope", otherID, "--instance", id},
		{"group", "rule", id, "--label", "region=asia", "--app", id, "--env", id, "--provider", "docker"},
		{"group", "rule", id, "--clear", "--preview"},
		{"grant", "create", "--role", "viewer", "--scope", id, "--member", id, "--included", "automatic"},
		{"grant", "create", "--role", "viewer", "--scope", id, "--member", id, "--included", "approval",
			"--cover-app", id, "--cover-instance", id},
		{"grant", "update", id, "--included", "none"},
		{"instance-grant", "list", "--instance", id}, {"instance-grant", "delete", id},
		{"instance-grant", "create", "--role", "operator", "--instance", id, "--member", id},
		{"access-request", "list"}, {"access-request", "list", "--rejected"},
		{"access-request", "approve", id, otherID}, {"access-request", "approve", "--all"},
		{"access-request", "reject", "--group", id, "--grant", id},
		{"instance", "label", id, "region=asia,tier=gold"}, {"instance", "label", id, ""},
		{"instance", "server-uuid", id, otherID}, {"instance", "server-uuid", id, ""},
		{"hold", "list", "--scope", id, "--instance", id, "--active"},
		{"hold", "apply", "--scope", id, "--reason", "maintenance", "--expires-at", "2026-12-31T00:00:00Z"},
		{"hold", "apply", "--instance", id, "--reason", "maintenance"},
		{"hold", "release", id, "--reason", "done"},
		{"quota", "list", "--scope", id, "--resource", "groups"},
		{"quota", "set", "--scope", id, "--resource", "groups", "--limit", "5"},
		{"quota", "set", "--scope", id, "--resource", "groups", "--limit", "2", "--principal-kind", "user",
			"--principal-id", id},
		{"quota", "update", id, "--limit", "3"},
		{"quota", "delete", id},
		{"quota", "preview", "--scope", id},
		{"quota", "preview", "--scope", id, "--principal-kind", "token", "--principal-id", id},
		{"policy", "create", "--kind", "protected", "--scope", id, "--path", "a.txt", "--volume", "worlds", "--note", "why"},
		{"instance", "protected-paths", id},
		{"bulk", "preview", "--scope", id, "--label", "region=asia"}, {"bulk", "list"}, {"bulk", "get", id},
		{"bulk", "start", "--all", "--yes"}, {"bulk", "stop", "--instance", id, "--digest", "abc"},
		{"bulk", "restart", "--app", id, "--env", id, "--provider", "docker", "--search", "lobby", "--digest", "abc",
			"--batch", "10", "--parallel", "2", "--failure-limit", "0", "--require-all"},
		{"bulk", "hold", "--all", "--yes", "--reason", "maintenance"},
		{"bulk", "release", "--all", "--yes", "--reason", "done"},
		{"bulk", "results", id, "--failed"}, {"bulk", "pause", id}, {"bulk", "resume", id}, {"bulk", "cancel", id},
		{"bulk", "retry", id},
		{"entry", "list", id, "--env", id, "--kind", "file", "--revision", "1"}, {"entry", "get", id},
		{"entry", "content", id},
		{"draft", "list", "--state", "open"}, {"draft", "get", id}, {"draft", "create", "Limits"},
		{"draft", "changes", id}, {"draft", "content", id, id}, {"draft", "remove", id, id},
		{"draft", "delete", id, id, "config.yml"}, {"draft", "preview", id},
		{"draft", "readiness", id},
		{"draft", "diff", id, "--app", id, "--env", id}, {"draft", "publish", id, "-m", "Publish"},
		{"draft", "discard", id},
		{"draft", "set", "file", id, id, "a.txt", "-f", "-", "--env", id, "--include", id},
		{"draft", "set", "patch", id, id, "a.yml", "-f", "-"},
		{"draft", "set", "exclusion", id, id, "a.txt"},
		{"draft", "set", "variable", id, id, "motd", "--value", "hello"},
		{"draft", "set", "variable", id, id, "password", "--secret", id, "--secret-version", "1"},
		{"draft", "set", "workload", id, id, "-f", "-"},
		{"revision", "list"}, {"revision", "get", "1"}, {"revision", "entries", "1"},
		{"revision", "revert", "1", "--undo", "--scope", id, "--env", id, "--title", "Back"},
		{"effective", "show", id, "--env", id}, {"effective", "files", id, "--env", id},
		{"effective", "content", id, "sample", "--env", id}, {"effective", "explain", id, "workload", "--env", id},
		{"secret", "list", "--scope", id}, {"secret", "get", id}, {"secret", "versions", id},
		{"secret", "reveal", id}, {"secret", "variables", id},
		{"variable", "protect", id, "--draft", id, "-m", "Protect"}, {"variable", "protect", id, "--preview"},
		{"variable", "expose", id, "--yes"}, {"variable", "expose", "--secret", id, "--yes"},
		{"release", "list", "--app", id}, {"release", "create", id, "--env", id}, {"release", "get", id},
		{"release", "manifest", id}, {"release", "content", id, "a.txt"},
		{"target", "list"}, {"target", "get", id, "--env", id}, {"target", "scale", id, "2", "--env", id},
		{"target", "set", id, "--env", id, "--label", "region=au", "--max-unavailable", "2"},
		{"deploy", id, "--env", id}, {"rollback", id, "--env", id, "--to", id},
		{"deployment", "list", "--state", "failed"}, {"deployment", "get", id}, {"deployment", "cancel", id},
		{"instance", "list", "--agent", id}, {"instance", "get", id}, {"instance", "start", id},
		{"instance", "stop", id}, {"instance", "restart", id}, {"instance", "restart", id, otherID},
		{"instance", "reinstall", id}, {"instance", "reinstall", id, otherID},
		{"restart", id, "--env", id},
		{"agent", "list", "--revoked"}, {"agent", "get", id}, {"agent", "update", id, "--cordon"},
		{"agent", "revoke", id},
		{"enrolment", "list"}, {"enrolment", "create", "--lifetime-minutes", "5"}, {"enrolment", "revoke", id},
		{"operation", "list", "--deployment", id, "--state", "queued"}, {"operation", "get", id},
		{"capacity"}, {"audit", "list", "--action", "grant.created"},
		{"audit", "list", "--principal", id, "--resource", id, "--actor-kind", "user", "--outcome", "denied",
			"--scope", id, "--env", id, "--request", "req", "--from", "2026-01-31T00:00:00Z",
			"--to", "2026-02-01T00:00:00+10:00"},
		{"audit", "list", "--installation", "--action", "session.created"},
		{"audit", "export", "--after", "3", "--scope", id},
		{"audit", "export", "--installation", "--outcome", "failed"},
		{"audit", "checkpoint"}, {"audit", "checkpoint", "--installation"}, {"audit", "key"},
		{"audit", "retention", "get"}, {"audit", "retention", "get", "--installation"},
		{"policy", "list", "--scope", id, "--kind", "publication"}, {"policy", "get", id}, {"policy", "versions", id},
		{"policy", "create", "--kind", "publication", "--scope", id, "--env", id, "--path", "a/**", "--approvals", "2",
			"--reviewer", id},
		{"policy", "update", id, "--mandatory", "--reviewer", ""}, {"policy", "delete", id},
		{"policy", "explain", id, "--env", id, "--path", "a.txt"},
		{"policy", "explain", id, "--kind", "loop", "--instance", id},
		{"policy", "create", "--kind", "loop", "--scope", id, "--instance", id, "--mode", "proposal"},
		{"proposal", "list", "--state", "open", "--kind", "publication", "--readiness"}, {"proposal", "get", id},
		{"proposal", "history", id}, {"proposal", "submit", id, "--reason", "Why", "--ticket", "OPS-1"},
		{"proposal", "approve", id, "--content", "a", "--impact", "b", "-m", "Good"},
		{"proposal", "reject", id, "-m", "No"}, {"proposal", "comment", id, "-m", "Hello"},
		{"proposal", "cancel", id}, {"proposal", "publish", id},
		{"proposal", "override", id, "--reason", "Outage", "--requirement", id + "@1"},
		{"deployment", "approval", id}, {"deployment", "approve", id, "--content", "a", "--impact", "b"},
		{"deployment", "reject", id, "-m", "No"}, {"deployment", "start", id},
		{"deployment", "override", id, "--reason", "Outage", "--requirement", id + "@1"},
		{"audit", "restart", "--reason", "Disk", "--code", "record_altered", "--sequence", "3"},
		{"audit", "restart", "--reason", "Disk", "--code", "record_altered", "--sequence", "3", "--installation"},
		{"audit", "destination", "list"}, {"audit", "destination", "list", "--installation"},
		{"audit", "destination", "get", id}, {"audit", "destination", "get", id, "--installation"},
		{"audit", "destination", "create", "siem", "--url", "https://logs.example.com/", "--credential-file", "-"},
		{"audit", "destination", "create", "siem", "--url", "https://logs.example.com/", "--installation", "--disabled"},
		{"audit", "destination", "update", id, "--enabled=false"},
		{"audit", "destination", "update", id, "--no-credential", "--installation"},
		{"audit", "destination", "delete", id}, {"audit", "destination", "delete", id, "--installation"},
		{"loop", "changes", "--state", "held,conflict", "--scope", id, "--group", id, "--env", id, "--instance", id,
			"--path", "config", "--open"},
		{"loop", "show", id}, {"loop", "decide", id, otherID, "--action", "publish", "--reason", "Tested"},
		{"loop", "credentials", id},
		{"loop", "credential", id + "@abc", "--key", "mail > password", "--decision", "adopt", "--reason", "Tested",
			"--action", "propose", "--name", "mail", "--scope", id, "--env", id, "--confirmation", "abc"},
		{"loop", "credential", id + "@abc", "--decision", "map", "--secret", id, "--reason", "Tested"},
		{"loop", "targets", "--scope", id, "--suspended"}, {"loop", "events", "--change", id, "--app", id, "--env", id},
		{"loop", "release", id, otherID, "--env", id, "--once", "--reason", "Checked"},
		{"master-key", "list"}, {"master-key", "activate", "abcdef", "--reason", "Yearly", "--abandon"},
		{"secret", "usage", id},
		{"webhook", "list"}, {"webhook", "get", id}, {"webhook", "delete", id},
		{"webhook", "create", "approvals", "--url", "https://example.com/", "--type", "deployment.held,proposal.*"},
		{"webhook", "update", id, "--enabled=false", "--type", ""}, {"webhook", "rotate-secret", id, "--overlap", "0"},
		{"webhook", "rotate-secret", id}, {"webhook", "deliveries", id, "--state", "failed"},
		{"mirror", "get"}, {"mirror", "delete"}, {"mirror", "test"}, {"mirror", "sync"}, {"mirror", "withheld"},
		{"mirror", "create", "https://git.example.com/a.git", "--token-file", "-", "--username", "bot", "--enabled"},
		{"mirror", "create", "git@git.example.com:a.git", "--generate-key", "--host-key", "ssh-ed25519 AAAA"},
		{"mirror", "update", "--enabled=false"}, {"mirror", "update", "--key-file", "-", "--branch", "mirror"},
		{"mirror", "scan-host", "git@git.example.com:a.git"}, {"mirror", "accept", strings.Repeat("a", 40)},
		{"mirror", "recovery", "list"}, {"mirror", "recovery", "get", id}, {"mirror", "recovery", "plan"},
		{"mirror", "recovery", "apply", "--commit", strings.Repeat("a", 40)}, {"mirror", "recovery", "execute", id},
		{"mirror", "recovery", "items", id, "--kind", "secret", "--status", "missing"},
		{"mirror", "recovery", "resume", id, "--skip-missing"}, {"mirror", "recovery", "cancel", id},
		{"console", "history", id, "--search", "joined", "--before", "9", "--limit", "5"},
		{"console", "send", id, "say hello"}, {"console", "send", id, "-"},
		{"file", "list", id, "--path", "world"}, {"file", "read", id, "a.txt"},
		{"file", "write", id, "a.txt", "-f", "-", "--expected", strings.Repeat("0", 64), "--managed"},
		{"file", "download", id, "a.txt", "-f", "-"},
		{"file", "upload", id, "command_test.go", "a.txt", "--replace"},
		{"file", "mkdir", id, "logs"}, {"file", "move", id, "a.txt", "b.txt"}, {"file", "delete", id, "a", "b"},
		{"file", "compress", id, "a.zip", "a", "b"}, {"file", "extract", id, "a.zip", "--target", "logs"},
		{"file", "copy", id, "a.txt", "b.txt"}, {"file", "copy", id, "a.txt", "b.txt", "--replace", "--managed"},
		{"file", "delete", id, "a", "--detach", "--managed"}, {"file", "fetch", id, "https://example.com/a", "a"},
		{"file", "job", "list", "--instance", id, "--state", "running", "--state", "queued", "--action", "copy"},
		{"file", "job", "list", "--group", id, "--agent", id, "--env", id}, {"file", "job", "get", id},
		{"file", "job", "wait", id}, {"file", "job", "cancel", id},
		{"file", "mode", id, "a.txt", "644"}, {"file", "mode", id, "a.txt", "0755", "--managed"},
		{"file", "search", id, "--path", "logs", "--name", "a", "--content", "b", "--kind", "file", "--min-size", "1",
			"--max-size", "10", "--modified-after", "2026-01-01T00:00:00Z", "--modified-before", "2027-01-01T00:00:00Z",
			"--managed", "--rendered=false", "--drifted", "--limit", "10", "--volume", "world"},
		{"template", "list", "--archived"}, {"template", "get", id}, {"template", "versions", id},
		{"template", "version", id, "2"}, {"template", "uses", id}, {"template", "archive", id},
		{"template", "restore", id},
		{"template", "create", "paper", "--scope", id, "-f", "-"}, {"template", "add", id, "-f", "-", "--note", "Newer"},
		{"template", "update", id, "--name", "paper", "--description", "Minecraft"},
		{"template", "import", "-", "--scope", id, "--port", "7777"},
		{"template", "import", "-", "--scope", id, "--template", id, "--preview"},
		{"template", "use", id, id, id, "--env", id, "--version", "2", "--set", "motd=a=b", "--secret", "token=" + id},
		{"import-profile", "sources"}, {"import-profile", "list"}, {"import-profile", "get", id},
		{"import-profile", "create", "dvc", "--endpoint", "https://s3.example.com", "--bucket", "example",
			"--access-key-id", "runtime", "--path-style"},
		{"import-profile", "update", id, "--name", "models"}, {"import-profile", "test", id},
		{"import-profile", "delete", id},
		{"panel", "connections", "list"},
		{"panel", "connections", "get", id},
		{"panel", "connections", "create", "pterodactyl", "--product", "pterodactyl",
			"--address", "https://panel.example.com", "--application-key-file", "-"},
		{"panel", "connections", "update", id, "--name", "panel", "--clear-client-key"},
		{"panel", "connections", "delete", id},
		{"panel", "imports", "list"},
		{"panel", "imports", "get", id},
		{"panel", "imports", "items", id, "--kind", "application", "--status", "planned"},
		{"panel", "imports", "plan", id, "--scope", id, "--env", id, "--provider", "docker"},
		{"panel", "imports", "apply", id, "--scope", id, "--env", id},
		{"panel", "imports", "execute", id},
		{"panel", "imports", "retry", id},
		{"recovery", "status"}, {"recovery", "list"}, {"recovery", "start"},
		{"recovery", "report", "failed", "--reference", "nightly", "--message", "full", "--size", "5"},
		{"recovery", "set", "--mode", "managed", "--cron", "0 3 * * 0", "--time-zone", "UTC", "--keep", "3"},
		{"update", "status"}, {"update", "check"}, {"update", "releases", "--channel", "beta"}, {"update", "release", "1.2.3"},
		{"update", "agents", "--standing", "behind", "--only-workspace"},
		{"update", "preview", "--version", "1.2.3", "--only", "agents", "--agent", id, "--snapshot", "external"},
		{"update", "start", "--yes", "--in-window", "--reason", "test"},
		{"update", "start", "--version", "1.2.3", "--digest", strings.Repeat("0", 64), "--only-workspace"},
		{"update", "run", "list", "--state", "failed"}, {"update", "run", "get", id}, {"update", "run", "agents", id},
		{"update", "run", "steps", id}, {"update", "pause", id}, {"update", "resume", id, "--retry-failed"},
		{"update", "cancel", id}, {"update", "settings", "get"},
		{"update", "settings", "set", "--channel", "beta", "--automatic", "minor", "--pin", "1.2.3",
			"--until-channel-release", "--time-zone", "Australia/Sydney", "--window", "saturday,sunday@03:00/2h", "--window",
			"daily@01:00/30m", "--batch", "2", "--failure-limit", "3", "--settle-seconds", "0", "--snapshot-days", "3"},
		{"storage", "list"}, {"storage", "check"}, {"storage", "check", "assets"}, {"storage", "accept", "assets"},
		{"registry", "list"}, {"registry", "delete", "registry.example.com:5000"},
		{"registry", "set", "registry.example.com", "--username", "deploy"},
		{"data", "list", "--agent", id}, {"data", "delete", id},
		{"data", "import", "start", id, "/srv/panel/server", "--volume", "world", "--exclude", "logs/**", "--exclude", "*.tmp",
			"--owner", "1000:1000", "--replace", "--idempotency-key", "one"},
		{"data", "import", "copy", id}, {"data", "import", "finish", id, "--source-stopped"}, {"data", "import", "cancel", id},
		{"data", "import", "list", "--instance", id}, {"data", "import", "get", id},
		{"data", "take", id, "world", id, "--replace", "--source-volume", "old"}, {"file", "read", id, "a.txt", "--volume", "world"}, {"instance", "crashes", id},
		{"webhook", "retry", id, id}, {"agent", "usage", id}, {"instance", "usage", id},
		{"instance", "metrics", id}, {"metric", "list", "--scope", id, "--env", id},
		{"metric", "instances", "players_online", "--scope", id, "--env", id, "--state", "stale"},
		{"instance", "usage", id, "--history", "--bucket", "15m", "--aggregate", "max",
			"--from", "2026-12-31T00:00:00Z", "--to", "2026-12-31T01:00:00Z"},
		{"monitoring", "overview", "--scope", id, "--app", id, "--env", id, "--provider", "docker",
			"--label", "region=asia", "--limit", "10"},
		{"audit", "retention", "set", "90"}, {"audit", "retention", "set", "forever", "--installation"},
		{"workflow", "list", "--scope", id, "--enabled", "true"}, {"workflow", "get", id},
		{"workflow", "create", "nightly", "--scope", id, "-f", "-"}, {"workflow", "update", id, "-f", "-"},
		{"workflow", "delete", id},
		{"workflow", "run", "list", "--workflow", id, "--instance", id, "--state", "succeeded"},
		{"workflow", "run", "get", id}, {"workflow", "run", "start", id, "--batch-size", "10", "--failure-limit", "2"},
		{"workflow", "run", "cancel", id}, {"workflow", "run", "retry", id, "--batch-size", "10", "--failure-limit", "2"},
		{"workflow", "schedule", "list", id},
		{"workflow", "schedule", "create", id, "--cron", "* * * * *", "--time-zone", "UTC", "--missed-run", "run_once",
			"--overlap", "cancel"},
		{"workflow", "schedule", "get", id},
		{"workflow", "schedule", "update", id, "--cron", "0 * * * *", "--time-zone", "UTC", "--enabled=false"},
		{"workflow", "schedule", "delete", id}, {"workflow", "schedule", "next", id, "--count", "3"},
		{"backup", "summary"}, {"backup", "list"}, {"backup", "show", id}, {"backup", "create", id},
		{"backup", "delete", id}, {"backup", "protect", id}, {"backup", "unprotect", id},
		{"backup", "restore", id}, {"backup", "restores"}, {"backup", "restore-status", id},
		{"backup", "accept", id}, {"backup", "undo", id, "--reason", "wrong backup"},
		{"backup", "delete-replaced", id, "--confirm"},
		{"backup", "policies", "list"}, {"backup", "policies", "get", id},
		{"backup", "policies", "create", "--name", "Nightly", "--scope", "."},
		{"backup", "policies", "update", id, "--name", "Nightly"},
		{"backup", "policies", "delete", id}, {"backup", "policies", "preview", "--name", "Nightly"},
		{"backup", "policies", "exemptions", "list", id},
		{"backup", "policies", "exemptions", "add", id, id, "--reason", "maintenance"},
		{"backup", "policies", "exemptions", "remove", id, id},
		{"backup", "batch", "backup", id}, {"backup", "batch", "restore", id, id},
		{"backup", "batch", "list"}, {"backup", "batch", "show", id}, {"backup", "batch", "retry", id},
		{"branding", "get"},
		{"branding", "set", "--application-name", "Acme Cloud", "--accent-light", "#0055cc", "--sign-in-message",
			"Use your work account."},
		{"branding", "upload", "mark", "command_test.go"}, {"branding", "remove", "mark"}, {"branding", "reset"},
		{"branding", "download", strings.Repeat("0", 64)},
	}

	for _, format := range []string{"table", "json", "yaml", "name"} {
		for _, arguments := range commands {
			run.input = "{\"operations\":[{\"op\":\"remove\",\"path\":[\"a\"]}]}\n"

			if arguments[0] == "template" {
				run.input = "{\"workload\":{\"image\":\"example/app:1\"}}"
			}

			if arguments[0] == "workflow" {
				run.input = "{\"name\":\"nightly\",\"steps\":[{\"kind\":\"wait\",\"seconds\":1}]," +
					"\"targets\":[{\"kind\":\"scope\",\"id\":\"" + id + "\"}]}"
			}

			if arguments[0] == "panel" {
				run.input = "panel-key-value"
			}

			result := run.exec(append(arguments, "-o", format)...)

			if result.code != 0 {
				test.Errorf("%v (%s) exited %d: %s", arguments, format, result.code, result.errors)
			}
		}
	}

	for _, arguments := range [][]string{{"secret", "create", "db", "--scope", id}, {"secret", "add-version", id}} {
		run.input = "value\n"

		if result := run.exec(arguments...); result.code != 0 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}

	// Whoever updates a remote installation may have nothing but this client, so no operation may be missing.
	used := map[string]bool{}

	for _, received := range stub.calls {
		used[received.route.Operation.OperationID] = true
	}

	document, _ := contract()

	for path, item := range document.Paths.Map() {
		for method, operation := range item.Operations() {
			if slices.ContainsFunc([]string{"updates", "branding", "recovery"}, func(tag string) bool {
				return slices.Contains(operation.Tags, tag)
			}) && !used[operation.OperationID] {
				test.Errorf("no command uses %s %s", method, path)
			}
		}
	}
}

func scope(id, path, slug string) map[string]any {
	return map[string]any{
		"id": id, "kind": "application", "slug": slug, "name": slug, "path": path, "includes": false,
		"createdAt": "2026-12-31T00:00:00Z",
	}
}

func TestListingFollowsCursorsAndShapesOutput(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if strings.Contains(received.query, "cursor=next") {
			return reply{body: map[string]any{"items": []any{scope(otherID, "b/lobby", "lobby")}}}
		}

		return reply{body: map[string]any{"items": []any{scope(firstID, "a/lobby", "lobby")}, "nextCursor": "next"}}
	})

	run := stub.session(test)

	var listing struct {
		Items  []map[string]any `json:"items"`
		Cursor string           `json:"nextCursor"`
	}

	result := run.exec("scope", "list", "-o", "json")

	if json.Unmarshal([]byte(result.output), &listing) != nil || len(listing.Items) != 2 || listing.Cursor != "" {
		test.Fatalf("complete listing: %s %s", result.output, result.errors)
	}

	if result := run.exec("scope", "list", "-o", "name"); result.output != "a/lobby\nb/lobby\n" {
		test.Fatalf("names: %q", result.output)
	}

	if result := run.exec("scope", "list", "-o", "yaml"); !strings.Contains(result.output, "  path: a/lobby\n") {
		test.Fatalf("yaml: %q", result.output)
	}

	if result := run.exec("scope", "list"); !strings.HasPrefix(result.output, "PATH ") {
		test.Fatalf("table: %q", result.output)
	}
}

func TestLimitStopsPaging(test *testing.T) {
	stub := newFake(test, func(call) reply {
		return reply{body: map[string]any{"items": []any{scope(firstID, "a", "a")}, "nextCursor": "next"}}
	})

	result := stub.session(test).exec("application", "list", "-o", "json")

	if result.code != 1 || !strings.Contains(result.errors, "repeated a page cursor") {
		test.Fatalf("a repeating cursor must end the listing: %d %s", result.code, result.errors)
	}

	stub = newFake(test, func(received call) reply {
		if !strings.HasPrefix(received.query, "limit=1&") {
			test.Errorf("page size: %s", received.query)
		}

		return reply{body: map[string]any{
			"items": []any{map[string]any{
				"id": firstID, "slug": "a", "name": "A", "createdAt": "2026-12-31T00:00:00Z",
			}},
			"nextCursor": "next",
		}}
	})

	result = stub.session(test).exec("environment", "list", "-o", "json", "--limit", "1")

	if result.code != 0 || !strings.Contains(result.output, `"nextCursor": "next"`) || len(stub.recorded()) != 1 {
		test.Errorf("limit: %d %s %s", result.code, result.output, result.errors)
	}
}

func TestScopePathsResolve(test *testing.T) {
	var target string

	stub := newFake(test, func(received call) reply {
		if strings.HasSuffix(received.path, "/scopes") {
			return reply{body: map[string]any{"items": []any{
				scope(firstID, "a/lobby", "lobby"), scope(otherID, "b/lobby", "lobby"),
				scope(spaceID, "b/game", "game"),
			}}}
		}

		target = received.path

		return reply{body: scope(firstID, "a/lobby", "lobby")}
	})

	run := stub.session(test)

	for reference, id := range map[string]string{"b/lobby": otherID, "/a/lobby/": firstID, "game": spaceID} {
		if result := run.exec("scope", "get", reference); result.code != 0 || !strings.HasSuffix(target, id) {
			test.Errorf("%s resolved to %s: %s", reference, target, result.errors)
		}
	}

	result := run.exec("scope", "get", "lobby")

	if result.code != 2 || !strings.Contains(result.errors, firstID) || !strings.Contains(result.errors, otherID) {
		test.Errorf("ambiguous slug: %d %s", result.code, result.errors)
	}

	if result := run.exec("scope", "get", "c/lobby"); result.code != 5 {
		test.Errorf("missing path: %d %s", result.code, result.errors)
	}
}

func TestExitCodes(test *testing.T) {
	for status, code := range map[int]int{400: 2, 401: 3, 403: 4, 404: 5, 409: 6, 422: 2, 500: 9, 503: 9} {
		stub := newFake(test, func(call) reply { return refusal(status, "some_code", "No.") })

		result := stub.session(test).exec("me", "-o", "json")

		var envelope struct {
			Error struct{ Code, Message, RequestID string }
		}

		if result.code != code || result.output != "" {
			test.Errorf("status %d exited %d with %q", status, result.code, result.output)
		}

		if json.Unmarshal([]byte(result.errors), &envelope) != nil || envelope.Error.Code != "some_code" {
			test.Errorf("status %d error: %s", status, result.errors)
		}
	}

	stub := newFake(test, automatic)

	run := stub.session(test)

	for _, arguments := range [][]string{
		{"bogus"}, {"scope", "bogus"}, {"me", "extra"}, {"me", "--bogus"}, {"me", "-o", "xml"},
		{"revision", "get", "zero"}, {"deploy"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}

	stub.server.Close()

	if result := run.exec("me"); result.code != 9 {
		test.Errorf("unreachable server exited %d: %s", result.code, result.errors)
	}
}

func TestSecretsStayOutOfDiagnostics(test *testing.T) {
	const value = "hunter2-\"quoted\"-value"

	stub := newFake(test, func(received call) reply {
		return refusal(http.StatusUnprocessableEntity, "validation_failed", "Bad value "+value+" from "+token)
	})

	run := stub.session(test)

	for _, format := range []string{"table", "json"} {
		run.input = value + "\n"

		result := run.exec("secret", "create", "db", "--scope", firstID, "-v", "-o", format)

		both := result.output + result.errors

		if result.code != 2 || strings.Contains(both, "hunter2") || strings.Contains(both, token) {
			test.Errorf("%s leaked or misreported: %d %s", format, result.code, both)
		}
	}

	var sent struct{ Value string }

	if json.Unmarshal([]byte(stub.recorded()[0].body), &sent) != nil || sent.Value != value {
		test.Errorf("value changed in transit: %q", sent.Value)
	}

	for _, arguments := range [][]string{
		{"secret", "create", "db", value}, {"secret", "add-version", "db", value}, {"login", value},
		{"secret", value}, {value}, {"me", "--token=" + value},
	} {
		if result := run.exec(arguments...); result.code != 2 || strings.Contains(result.errors, "hunter2") {
			test.Errorf("argument echoed or accepted: %d %s", result.code, result.errors)
		}
	}
}

func TestCredentialsNeedSafeTransport(test *testing.T) {
	run := &session{environment: map[string]string{
		"RUNTIME_SERVER": "http://runtime.invalid", "RUNTIME_TOKEN": token,
		"RUNTIME_CONFIG": test.TempDir() + "/config.json",
	}}

	if result := run.exec("me"); result.code != 2 || !strings.Contains(result.errors, "plain HTTP") {
		test.Errorf("plain HTTP: %d %s", result.code, result.errors)
	}

	if result := run.exec("me", "--allow-insecure-http"); result.code != 9 {
		test.Errorf("allowed plain HTTP: %d %s", result.code, result.errors)
	}

	run.environment["RUNTIME_SERVER"] = "https://ada:pass-word@runtime.invalid"

	if result := run.exec("me"); result.code != 2 || strings.Contains(result.errors, "pass-word") {
		test.Errorf("userinfo: %d %s", result.code, result.errors)
	}
}

func TestContextsKeepCredentialsPrivate(test *testing.T) {
	stub := newFake(test, automatic)

	other := newFake(test, automatic)

	path := test.TempDir() + "/nested/config.json"

	run := &session{environment: map[string]string{"RUNTIME_CONFIG": path}, input: token + "\n"}

	if result := run.exec("context", "add", "main", "--server", stub.server.URL, "-w", spaceID); result.code != 0 {
		test.Fatal(result.errors)
	}

	result := run.exec("context", "list", "-o", "json")

	if strings.Contains(result.output, token) || !strings.Contains(result.output, `"authenticated": true`) {
		test.Fatalf("listing: %s", result.output)
	}

	content, err := os.ReadFile(path)

	if err != nil || !strings.Contains(string(content), token) {
		test.Fatalf("credential not stored: %v", err)
	}

	run.input = ""

	if result := run.exec("me"); result.code != 0 {
		test.Fatal(result.errors)
	}

	if got := stub.recorded()[0].header.Get("Authorization"); got != "Bearer "+token {
		test.Errorf("authorisation: %q", got)
	}

	run.exec("me", "--server", other.server.URL)

	if got := other.recorded()[0].header.Get("Authorization"); got != "" {
		test.Errorf("stored credential sent to another server: %q", got)
	}

	if result := run.exec("context", "remove", "main"); result.code != 0 {
		test.Fatal(result.errors)
	}

	if content, _ := os.ReadFile(path); strings.Contains(string(content), token) {
		test.Error("credential survived removal")
	}
}

func TestSessionLoginAndLogout(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if received.method == http.MethodPost {
			answer := automatic(received)

			answer.headers = map[string]string{"Set-Cookie": "runtime_session=cookie-value; Path=/; HttpOnly"}

			return answer
		}

		return automatic(received)
	})

	run := stub.session(test)

	delete(run.environment, "RUNTIME_TOKEN")

	run.input = "correct horse battery\n"

	result := run.exec("login", "--email", "ada@example.com")

	if result.code != 0 || strings.Contains(result.output+result.errors, "cookie-value") {
		test.Fatalf("login: %d %s", result.code, result.errors)
	}

	if result := run.exec("logout"); result.code != 0 {
		test.Fatal(result.errors)
	}

	last := stub.recorded()[1]

	if last.header.Get("Cookie") != "runtime_session=cookie-value" || last.header.Get("Origin") != stub.server.URL {
		test.Errorf("session request headers: %v", last.header)
	}
}

func TestSessionKeepsThePublicAddress(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		answer := automatic(received)
		answer.headers = map[string]string{"Set-Cookie": "runtime_session=cookie-value; Path=/; HttpOnly"}

		return answer
	})

	run := stub.session(test)

	delete(run.environment, "RUNTIME_TOKEN")

	run.input = "correct horse battery\n"

	arguments := []string{"login", "--email", "ada@example.com", "--public-url", "https://runtime.example.com/"}

	if result := run.exec(arguments...); result.code != 0 {
		test.Fatal(result.errors)
	}

	if result := run.exec("logout"); result.code != 0 {
		test.Fatal(result.errors)
	}

	if origin := stub.recorded()[1].header.Get("Origin"); origin != "https://runtime.example.com" {
		test.Errorf("origin after signing in through another address: %s", origin)
	}

	if result := run.exec("me", "--public-url", "runtime.example.com"); result.code != 2 {
		test.Errorf("a public URL without a scheme: %d %s", result.code, result.errors)
	}
}

func TestLoginAnswersTheSecondFactor(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		switch received.method + strings.TrimPrefix(received.path, "/api/v1") {
		case "POST/sessions":
			return reply{
				status: 202,
				body: map[string]any{
					"methods": []string{"totp"}, "recoveryCodes": true, "expiresAt": "2026-12-31T00:00:00Z",
				},
				headers: map[string]string{"Set-Cookie": "runtime_challenge=challenge-value; Path=/; HttpOnly"},
			}
		case "POST/sessions/challenge":
			answer := automatic(received)
			answer.headers = map[string]string{"Set-Cookie": "runtime_session=cookie-value; Path=/; HttpOnly"}

			return answer
		default:
			return automatic(received)
		}
	})

	for code, field := range map[string]string{"123456": "code", "abcd-efgh-ijkl": "recoveryCode"} {
		run := stub.session(test)

		delete(run.environment, "RUNTIME_TOKEN")

		run.input = "correct horse battery\n" + code + "\n"
		result := run.exec("login", "--email", "ada@example.com")

		if result.code != 0 || strings.Contains(result.output+result.errors, "-value") ||
			strings.Contains(result.output+result.errors, code) {
			test.Fatalf("login: %d %s", result.code, result.errors)
		}

		answered := stub.recorded()[len(stub.recorded())-1]

		if answered.header.Get("Cookie") != "runtime_challenge=challenge-value" ||
			!strings.Contains(answered.body, `"`+field+`":"`+code+`"`) {
			test.Errorf("the challenge was answered with %v %s", answered.header, answered.body)
		}

		if result := run.exec("me"); result.code != 0 {
			test.Errorf("the session was not kept: %s", result.errors)
		}
	}
}

func TestAccountSecretsAreRead(test *testing.T) {
	stub := newFake(test, automatic)
	run := stub.session(test)

	run.input = "reset-code-value\nnew horse battery\n"

	if result := run.exec("account", "recover"); result.code != 0 || strings.Contains(result.errors, "battery") {
		test.Fatalf("recover: %d %s", result.code, result.errors)
	}

	run.input = "123456\n"

	if result := run.exec("account", "add-authenticator", "phone"); result.code != 0 {
		test.Fatalf("add-authenticator: %d %s", result.code, result.errors)
	}

	for _, arguments := range [][]string{
		{"role", "create", "deployer"}, {"role", "update", firstID, "--name", "a"}, {"group-mapping", "create"},
		{"identity-provider", "create", "Directory"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d", arguments, result.code)
		}
	}
}

func TestRetriesOnlyRepeatableRequests(test *testing.T) {
	failures := 2

	stub := newFake(test, func(received call) reply {
		if failures > 0 {
			failures--

			return refusal(http.StatusServiceUnavailable, "unavailable", "Later.")
		}

		return automatic(received)
	})

	run := stub.session(test)

	if result := run.exec("instance", "restart", firstID); result.code != 0 {
		test.Fatal(result.errors)
	}

	calls := stub.recorded()

	key := calls[0].header.Get("Idempotency-Key")

	if len(calls) != 3 || key == "" || calls[2].header.Get("Idempotency-Key") != key || calls[2].body != calls[0].body {
		test.Fatalf("idempotent retry: %d calls", len(calls))
	}

	for _, arguments := range [][]string{
		{"draft", "create", "Once"}, {"token", "revoke", firstID},
	} {
		stub.calls, failures = nil, 1

		if result := run.exec(arguments...); result.code != 9 || len(stub.recorded()) != 1 {
			test.Errorf("%v was repeated: %d calls, exit %d", arguments, len(stub.recorded()), result.code)
		}
	}

	stub.calls, failures = nil, 100

	if result := run.exec("me"); result.code != 9 || len(stub.recorded()) != 4 {
		test.Errorf("retries are not bounded: %d calls", len(stub.recorded()))
	}
}

func TestBatchReportsEachInstance(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if received.method != http.MethodPost {
			return automatic(received)
		}

		return reply{body: map[string]any{"items": []any{
			map[string]any{"instanceId": firstID, "error": map[string]any{"code": "agent_revoked", "message": "Gone."}},
			map[string]any{"instanceId": otherID, "error": map[string]any{"code": "not_found", "message": "Unseen."}},
		}}}
	})

	run := stub.session(test)

	result := run.exec("instance", "stop", firstID, otherID, firstID)

	if result.code != 7 || !strings.Contains(result.output, "agent_revoked") || !strings.Contains(result.output, "not_found") {
		test.Fatalf("exit %d: %s %s", result.code, result.output, result.errors)
	}

	calls := stub.recorded()

	if last := calls[len(calls)-1]; strings.Count(last.body, firstID) != 1 || last.header.Get("Idempotency-Key") == "" {
		test.Fatalf("unexpected request %s", last.body)
	}

	if result := run.exec("instance", "stop"); result.code != 2 {
		test.Fatalf("no instance exited %d", result.code)
	}
}

func deployment(state string) map[string]any {
	return map[string]any{
		"id": firstID, "applicationId": firstID, "environmentId": firstID, "releaseId": otherID, "state": state,
		"kind": "release", "failureThreshold": 1, "automaticRollback": false, "live": false, "cancelling": false, "createdAt": "2026-12-31T00:00:00Z",
		"author":   map[string]any{"kind": "user", "name": "Ada"},
		"progress": map[string]any{"total": 2, "succeeded": 1, "failed": 0},
	}
}

func fileJob(state string) map[string]any {
	job := map[string]any{
		"id": firstID, "instanceId": firstID, "applicationId": firstID, "environmentId": firstID, "agentId": firstID,
		"action": "copy", "path": "a", "target": "b", "state": state, "cancelling": false, "connected": true,
		"replace": false, "managed": false, "concealed": false, "items": 3, "bytes": 2 << 20, "totalItems": 9,
		"changed": 0, "skipped": 0, "partial": false, "author": map[string]any{"kind": "user", "name": "Ada"},
		"createdAt": "2026-12-31T00:00:00Z", "expiresAt": "2027-01-01T00:00:00Z",
	}
	if state == "running" {
		job["phase"] = "preparing"
	} else {
		job["finishedAt"] = "2026-12-31T00:00:01Z"
	}
	return job
}

func TestFileCommandsWaitForTheirJob(test *testing.T) {
	for state, code := range map[string]int{"succeeded": 0, "failed": 7, "cancelled": 7} {
		polls := 0
		stub := newFake(test, func(received call) reply {
			if received.method == http.MethodPost {
				return reply{status: http.StatusAccepted, body: fileJob("running")}
			}
			if polls++; polls < 3 {
				return reply{body: fileJob("running")}
			}
			return reply{body: fileJob(state)}
		})
		result := stub.session(test).exec("file", "copy", firstID, "a", "b", "-o", "name")
		if result.code != code || result.output != firstID+"\n" || polls != 3 {
			test.Errorf("%s exited %d after %d polls: %q %s", state, result.code, polls, result.output, result.errors)
		}
		if !strings.Contains(result.errors, "preparing, 3 of 9 items, 2.0 MiB") {
			test.Errorf("progress: %s", result.errors)
		}
		if stub.recorded()[0].header.Get("Idempotency-Key") == "" {
			test.Error("the job was started without an idempotency key")
		}
	}
}

func TestInterruptLeavesTheFileJob(test *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stub := newFake(test, func(received call) reply {
		if received.method == http.MethodPost {
			return reply{status: http.StatusAccepted, body: fileJob("running")}
		}
		time.AfterFunc(20*time.Millisecond, cancel)
		return reply{body: fileJob("running")}
	})
	result := stub.session(test).within(ctx, "file", "delete", firstID, "a")
	if result.code != 130 || !strings.Contains(result.errors, "file job cancel "+firstID) {
		test.Errorf("interrupt exited %d: %s", result.code, result.errors)
	}
	for _, received := range stub.recorded() {
		if strings.HasSuffix(received.path, "/cancel") {
			test.Error("the interrupt cancelled the job")
		}
	}
}

func TestDeployWaits(test *testing.T) {
	for state, code := range map[string]int{"succeeded": 0, "failed": 7, "cancelled": 7, "awaiting_approval": 7, "running": 8} {
		polls := 0

		stub := newFake(test, func(received call) reply {
			switch {
			case strings.HasSuffix(received.path, "/release-deployments"):
				return reply{status: http.StatusCreated, body: map[string]any{
					"release": map[string]any{
						"id": otherID, "applicationId": firstID, "environmentId": firstID, "revision": 3, "digest": "a",
						"fileCount": 1, "author": map[string]any{"kind": "user", "name": "Ada"},
						"createdAt": "2026-12-31T00:00:00Z",
					},
					"deployment": deployment("pending"),
				}}
			case received.method == http.MethodPost:
				return reply{status: http.StatusCreated, body: deployment("pending")}
			}

			if polls++; polls < 3 {
				return reply{body: deployment("running")}
			}

			return reply{body: deployment(state)}
		})

		result := stub.session(test).exec(
			"deploy", firstID, "--env", firstID, "--wait", "--timeout", "2s", "-o", "name")

		if result.code != code {
			test.Errorf("%s exited %d: %s", state, result.code, result.errors)
		}

		if state != "running" && result.output != firstID+"\n" {
			test.Errorf("%s output: %q", state, result.output)
		}

		if calls := stub.recorded(); calls[0].header.Get("Idempotency-Key") == "" {
			test.Error("the release and deployment were requested without an idempotency key")
		}
	}
}

func TestAdministrativeRequest(test *testing.T) {
	stub := newFake(test, automatic)
	run := stub.session(test)
	run.input = "action: policy.delete\nresourceId: " + firstID + "\n"

	result := run.exec("proposal", "request", "-f", "-", "--reason", "Unused")

	if result.code != 0 || !strings.Contains(stub.recorded()[0].body, `"action":"policy.delete"`) {
		test.Errorf("request exited %d: %s", result.code, result.errors)
	}
}

func TestDecisionsNameWhatWasReviewed(test *testing.T) {
	stub := newFake(test, automatic)
	run := stub.session(test)

	for _, arguments := range [][]string{
		{"proposal", "approve", firstID}, {"deployment", "approve", firstID, "--content", "a"},
		{"proposal", "override", firstID, "--reason", "Outage"},
		{"proposal", "override", firstID, "--requirement", firstID + "@1"},
		{"deployment", "override", firstID, "--reason", "Outage", "--requirement", firstID},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d", arguments, result.code)
		}
	}

	if len(stub.recorded()) != 0 {
		test.Error("an incomplete decision was sent")
	}
}

func TestInterruptEndsWait(test *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	stub := newFake(test, func(call) reply {
		time.AfterFunc(20*time.Millisecond, cancel)

		return reply{body: deployment("running")}
	})

	if result := stub.session(test).within(ctx, "deployment", "watch", firstID); result.code != 130 {
		test.Errorf("interrupt exited %d: %s", result.code, result.errors)
	}
}

func TestRollbackPicksEarlierRelease(test *testing.T) {
	var released string

	stub := newFake(test, func(received call) reply {
		switch {
		case strings.Contains(received.path, "/targets/"):
			answer := automatic(received)

			answer.body.(map[string]any)["activeReleaseId"] = otherID

			return answer
		case received.method == http.MethodPost:
			released = received.body

			return reply{status: http.StatusCreated, body: deployment("pending")}
		}

		earlier := deployment("succeeded")

		earlier["releaseId"] = spaceID

		return reply{body: map[string]any{"items": []any{deployment("succeeded"), earlier}}}
	})

	result := stub.session(test).exec("rollback", firstID, "--env", firstID)

	if result.code != 0 || !strings.Contains(released, spaceID) {
		test.Errorf("rollback: %d %s %s", result.code, released, result.errors)
	}
}

func TestApplyDiscardsBlockedDraft(test *testing.T) {
	var blocked bool

	stub := newFake(test, func(received call) reply {
		if strings.HasSuffix(received.path, "/preview") {
			return reply{body: map[string]any{
				"items": []any{}, "conflicts": []any{},
				"violations": []any{map[string]any{
					"code": "mandatory_override", "message": "No.", "introduced": blocked,
				}},
			}}
		}

		return automatic(received)
	})

	run := stub.session(test)

	for _, expected := range []struct {
		blocked bool
		code    int
		last    string
	}{{true, 6, http.MethodDelete}, {false, 0, http.MethodPost}} {
		blocked, run.input, stub.calls = expected.blocked, "max: 50\n", nil

		result := run.exec("apply", firstID, "config.yml", "-f", "-", "-o", "name")

		calls := stub.recorded()

		if result.code != expected.code || calls[len(calls)-1].method != expected.last {
			test.Errorf("blocked=%v: %d %s", expected.blocked, result.code, result.errors)
		}
	}

	blocked, run.input, stub.calls = false, "max: 50\n", nil

	result := run.exec("apply", firstID, "config.yml", "-f", "-", "--dry-run", "-o", "json")

	calls := stub.recorded()

	if result.code != 0 || calls[len(calls)-1].method != http.MethodDelete || !json.Valid([]byte(result.output)) {
		test.Errorf("dry run: %d %s", result.code, result.errors)
	}
}

func TestEventsStream(test *testing.T) {
	stub := newFake(test, func(call) reply {
		return reply{
			headers: map[string]string{"Content-Type": "text/event-stream"},
			raw:     "id: 1\nevent: stream.ready\ndata: {\"id\":\"1\",\"type\":\"stream.ready\"}\n\n",
		}
	})

	result := stub.session(test).exec("events", "-o", "json")

	if result.code != 9 || !strings.Contains(result.output, `"type":"stream.ready"`) {
		test.Errorf("events: %d %q %s", result.code, result.output, result.errors)
	}
}
