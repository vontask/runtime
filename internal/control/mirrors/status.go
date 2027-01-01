package mirrors

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/mirrors/remote"
)

// StateClause is the state of a mirror m whose workspace is w, as SQL.
const StateClause = `CASE WHEN NOT m.enabled THEN 'disabled' WHEN m.ciphertext IS NULL THEN 'credential_required'
	WHEN m.divergence IS NOT NULL THEN 'diverged'
	WHEN m.attempts > 0 THEN 'failing' WHEN m.mirrored_at IS NULL OR w.revision > m.revision THEN 'pending'
	ELSE 'current' END`

const codeCredential = "credential_required"

const describe = `
	SELECT m.id, m.url, m.branch, m.enabled, m.include_allowed, m.host_keys, m.credential_kind, m.username,
		m.public_key, m.generated, m.credential_at, ` + StateClause + `, m.revision, w.revision,
		greatest(w.revision - m.revision, 0),
		(SELECT r.created_at FROM revisions r WHERE r.workspace_id = w.id AND r.number = m.revision + 1),
		m.commit, jsonb_array_length(m.omissions), m.mirrored_at, m.checked_at, m.divergence, m.attempts,
		m.failing_since, m.code, CASE WHEN m.enabled AND m.ciphertext IS NOT NULL THEN m.next_at END, m.author_kind,
		m.author_id, m.author_name, m.created_at, m.updated_at
	FROM mirrors m JOIN workspaces w ON w.id = m.workspace_id WHERE m.workspace_id = $1`

// messages explains the codes of failures. None of them repeats what a host said.
var messages = map[string]string{
	remote.CodeAddress: "Runtime does not connect to private or reserved addresses. The operator of the server can permit " +
		"this network with RUNTIME_DELIVERY_NETWORKS.",
	remote.CodeUnreachable: "The host could not be reached. Check the address, and that the host is running.",
	remote.CodeTimeout:     "The host did not answer in time. Check that the server can reach it.",
	remote.CodeTLS: "The certificate of the host could not be verified. Use the name in the certificate, which an " +
		"authority that the server trusts has to issue.",
	remote.CodeRedirected: "The host redirected to another address. Change the mirror to that address if you trust it.",
	remote.CodeHost: "The host identified itself with a key that is not stored with the mirror. Scan it again, and " +
		"compare the fingerprints before you replace the keys.",
	remote.CodeAccess: "The host refused the credential, or the credential may not write. Enter a token that may read and " +
		"write this repository, or add the public key as a deploy key with write access.",
	remote.CodeRepository: "The host knows no such repository, or hides it from this credential. Check the address and what the " +
		"credential may access.",
	remote.CodePush:                          "The host refused the commits. Check its rules for the branch and its limit on size.",
	remote.CodeProtocol:                      "The answer of the host could not be understood.",
	remote.CodeCredential:                    "The stored credential cannot be decrypted. Enter it again.",
	remote.CodeCommit:                        "The repository does not have this commit, or the host does not hand it out.",
	remote.CodeSize:                          "The repository is larger than Runtime downloads.",
	codeCredential:                           "The mirror has no credential for its address. Enter one.",
	codeInternal:                             "An unexpected error occurred. The log of the server has more about it.",
	codeFormat:                               "The commit uses a format that this version of Runtime does not know.",
	codeInvalid:                              "The commit is not a valid mirror, or somebody has edited it.",
	codeOccupied:                             "The workspace has received other configuration since the recovery was planned.",
	codeForbidden:                            "The person who asked for the recovery no longer has the permissions that it needs.",
	codeContent:                              "The repository lists this without its content. Add it to the draft by hand.",
	codeArchived:                             "It was archived, so it is left out.",
	codeDatastore:                            "Register the datastore in this workspace and bind it again.",
	codeDependency:                           "It needs something that is missing.",
	codeRedirected:                           "The mirror has another address than the recovery. Create a new recovery.",
	string(generated.MirrorForeignCommits):   "Somebody else added commits to the branch. Accept them, or choose another branch or repository.",
	string(generated.MirrorHistoryRewritten): "The history of the branch was rewritten. Accept what is there, or choose another branch or repository.",
	string(generated.MirrorRevisionAhead):    "The repository has revisions that this database lacks. Look at them before you accept the branch.",
	string(generated.MirrorOtherWorkspace):   "The branch mirrors another workspace. Recover from it, or choose another branch or repository.",
	string(generated.MirrorForeignRepository): "The branch holds something that is not a mirror. Choose another branch or repository.",
}

func explain(code *string) *string {
	if code == nil {
		return nil
	}

	message, known := messages[*code]

	if !known {
		message = "The operation failed."
	}

	return &message
}

func find(ctx context.Context, source database.Source, workspace uuid.UUID) (generated.Mirror, error) {
	rows, err := source.Query(ctx, describe, workspace)

	if err != nil {
		return generated.Mirror{}, fmt.Errorf("read mirror: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanMirror)

	if errors.Is(err, pgx.ErrNoRows) {
		return found, fault.Missing("mirror")
	}

	if err != nil {
		return found, fmt.Errorf("read mirror: %w", err)
	}

	return found, nil
}

func scanMirror(row pgx.CollectableRow) (generated.Mirror, error) {
	var found generated.Mirror
	var kind *generated.MirrorCredentialKind
	var credential generated.MirrorCredential
	var generatedKey bool
	var hosts []string
	var stored *divergence

	err := row.Scan(
		&found.ID, &found.URL, &found.Branch, &found.Enabled, &found.IncludeAllowed, &hosts, &kind,
		&credential.Username, &credential.PublicKey, &generatedKey, &credential.UpdatedAt, &found.State,
		&found.MirroredRevision, &found.PublishedRevision, &found.PendingRevisions, &found.BehindSince, &found.Commit,
		&found.WithheldEntries, &found.MirroredAt, &found.CheckedAt, &stored, &found.Attempts, &found.FailingSince,
		&found.Code, &found.NextAttemptAt, &found.Author.Kind, &found.Author.ID, &found.Author.Name, &found.CreatedAt,
		&found.UpdatedAt,
	)

	if err != nil {
		return found, err
	}

	if stored != nil {
		found.Divergence = &stored.MirrorDivergence
	}

	found.Message = explain(found.Code)
	found.HostKeys = []generated.MirrorHostKey{}

	for _, text := range hosts {
		key, err := remote.ParseHost(text)

		if err != nil {
			return found, fmt.Errorf("read host key: %w", err)
		}

		found.HostKeys = append(found.HostKeys, presentKey(key))
	}

	if kind == nil {
		return found, nil
	}

	credential.Kind, found.Credential = *kind, &credential

	if credential.PublicKey != nil {
		key, err := remote.ParsePublic(*credential.PublicKey)

		if err != nil {
			return found, fmt.Errorf("read public key: %w", err)
		}

		credential.Fingerprint = new(ssh.FingerprintSHA256(key))
		credential.Generated = &generatedKey
	}

	return found, nil
}

func presentKey(key ssh.PublicKey) generated.MirrorHostKey {
	return generated.MirrorHostKey{
		Algorithm: key.Type(), Fingerprint: ssh.FingerprintSHA256(key), PublicKey: remote.FormatKey(key),
	}
}
