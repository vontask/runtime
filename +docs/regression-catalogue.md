# Regression Catalogue

Behaviours and failure cases that Vontask Runtime must preserve, improve, or deliberately drop, learned from the
reference implementation. Each item is a requirement, not a statement that it exists. Evidence paths, test names, and
commit hashes refer to the reference repository.

**preserve** keeps the behaviour, **improve** keeps its purpose with a better mechanism, and **drop** removes it for the
stated reason. **introduce** adds a requirement the reference never had. Cite items by ID. An ID is never reused.

## Annotated Contents

- [Resolution](#resolution) - **Mandatory:** Overlay order, selection, caching, and provenance.
- [Environments And Patches](#environments-and-patches) - **Mandatory:** Environment isolation, variants, and patch
  safety.
- [Variables And Secrets](#variables-and-secrets) - **Mandatory:** Substitution, disclosure, and secret handling.
- [Assets](#assets) - **Mandatory:** Large binaries, their ownership, and their retention.
- [Staging And Promotion](#staging-and-promotion) - **Mandatory:** Preparation, verification, and the order of live
  changes.
- [Recovery And Rollback](#recovery-and-rollback) - **Mandatory:** Last known good, backups, and failure after
  promotion.
- [Ownership](#ownership) - **Mandatory:** Which files Runtime may replace or delete.
- [Loop Reconciliation](#loop-reconciliation) - **Mandatory:** Capturing live edits and applying source changes.
- [Publication And Conflicts](#publication-and-conflicts) - **Mandatory:** Turning captured or authored changes into
  revisions.
- [Churn](#churn) - **Mandatory:** Software that rewrites its own files.
- [Destructive-Change Protection](#destructive-change-protection) - **Mandatory:** Stopping damage from being recorded
  as intent.
- [Discovery](#discovery) - **Mandatory:** Finding configuration that nothing owns yet.
- [Sensitive Values](#sensitive-values) - **Mandatory:** Detecting, adopting, and converting credentials.
- [Providers And Inventory](#providers-and-inventory) - **Mandatory:** What agents and the control plane may conclude
  from observation.
- [Failure Isolation And Reporting](#failure-isolation-and-reporting) - **Mandatory:** Keeping one fault small and
  visible.
- [Disconnection And Governance](#disconnection-and-governance) - **Mandatory:** Authority, policy, and evidence while
  contact is lost.

## Resolution

### RC-RES-01

**Disposition:** preserve. Deployment and live synchronisation that resolve sources separately can disagree about which
file a path comes from.

**Required:** Deployment, Loop, and previews use one pure resolver and produce the same manifest for the same revision
and target.

**Evidence:** `+docs/hot-sync/source-resolution.md`,
`tests/test_hot_sync.py::test_build_tree_reuses_overlay_and_runcommon_semantics`

### RC-RES-02

**Disposition:** preserve. Two sources at one precedence that produce one destination would be decided by filesystem
ordering.

**Required:** Reject equal-precedence collisions, including case-only and file-versus-directory collisions, before a
release exists.

**Evidence:** `image/runtime_overlay.py`, `+docs/hot-sync/source-resolution.md`

### RC-RES-03

**Disposition:** preserve. A nested selection rule that re-enables what an ancestor excluded makes exclusions
untrustworthy.

**Required:** Selection is applied before precedence. An unselected entry is skipped and never hides or removes a local
entry.

**Evidence:** `tests/test_runtime_overlay.py::test_directory_exclude_with_file_include_cannot_reenable_parent`,
`tests/test_runtime_overlay.py::test_excluded_shared_file_does_not_remove_server_local_file`

### RC-RES-04

**Disposition:** improve. Cached resolved trees built by an older resolver could publish a stale or empty value after
the fix shipped.

**Required:** Every cached or reused tree is keyed by resolver and renderer version as well as content. An unknown
version disables reuse.

**Evidence:** `tests/test_hot_sync.py::test_program_change_invalidates_the_cached_tree`,
`tests/test_hot_sync.py::test_unknown_program_revision_is_never_reused`

### RC-RES-05

**Disposition:** preserve. Mapping a live file back by its name can write one environment's content into another source.

**Required:** Record the contributing entries for every resolved path and use only that record to attribute a live
change.

**Evidence:** `tests/test_hot_bidirectional.py::test_environment_provenance_is_source_only_and_tracks_revisions`

### RC-RES-06

**Disposition:** improve. Duplicate builds of one plugin reached a deployed tree and were removed by a filename and
version heuristic.

**Required:** Report two artefacts that provide the same component as a resolution problem. Do not silently pick a
winner.

**Evidence:** `tests/plugin_dedupe_test.sh`, `image/modules/overlays.sh`

### RC-RES-07

**Disposition:** preserve. A byte order mark in one text configuration broke its consumer and produced commits that
differed only by it.

**Required:** Normalise a leading BOM identically when resolving and when capturing, and never for binary content.

**Evidence:** b38bc929d, `tests/test_runtime_text.py`,
`tests/test_hot_bidirectional.py::test_bom_only_live_change_does_not_publish_or_echo`

## Environments And Patches

### RC-ENV-01

**Disposition:** improve. An edit made in one environment to a shared file changed what another environment ran.

**Required:** A change originating in one environment writes only that environment's entry or patch. The general entry
changes only by explicit, authorised intent.

**Evidence:** `tests/test_hot_bidirectional.py::test_conflicting_environment_edit_splits_atomically`,
`+docs/hot-sync/environment-split.md`

### RC-ENV-02

**Disposition:** preserve. Splitting a shared source copied drifted shared content over the other environment's real
variant.

**Required:** Creating an environment override never creates, rewrites, or removes an entry for any other environment.

**Evidence:** c1ee7221d, `tests/test_hot_assets.py::test_asset_split_preserves_an_existing_peer_variant`

### RC-ENV-03

**Disposition:** preserve. The peer's content was re-read at publication time, after the editor's own change had landed.

**Required:** Anything preserved for an unaffected target is captured from the base revision of the decision, not from
the latest one.

**Evidence:** c2077175d,
`tests/test_hot_bidirectional.py::test_split_peer_keeps_decided_content_when_shared_source_is_republished`

### RC-ENV-04

**Disposition:** improve. When the list of participating environments was unavailable, edits could not safely be written
to a shared source.

**Required:** The control plane derives affected environments from its own targets. If impact cannot be computed, hold
the change and say why.

**Evidence:** `tests/test_hot_bidirectional.py::test_unavailable_inventory_defers_instead_of_splitting`,
`tests/test_hot_bidirectional.py::test_unconfigured_inventory_pauses_shared_publication`

### RC-ENV-05

**Disposition:** drop. Automatic split and reconsolidation rewrote the same files every few minutes and broke references
to them.

**Required:** Drop. Environment entries and patches express divergence without moving the shared entry. Removing a
redundant override is a user action. Reason: path churn and merge noise.

**Evidence:** `+docs/runtime-improvements.md`,
`tests/test_hot_bidirectional.py::test_identical_variants_are_reconsolidated`

### RC-ENV-06

**Disposition:** preserve. Merging a server's own variant with an inherited one deleted the shared source other servers
still used.

**Required:** No automatic clean-up may remove an entry at a scope that any other application or environment resolves.

**Evidence:** 655212b26, `tests/test_hot_assets.py::test_inherited_variant_is_not_merged_with_a_server_variant`

### RC-ENV-07

**Disposition:** drop. Environment suffixes in filenames produced compounded names and needed an escape for literal
names.

**Required:** Drop. The environment is a field of the entry key and paths are never parsed for it. Reason: a whole class
of naming faults disappears.

**Evidence:** 986337118, `tests/test_hot_assets.py::test_literal_environment_names_are_escaped_for_the_repository`

### RC-ENV-08

**Disposition:** preserve. A value that changed upstream can be silently overwritten by an override authored against the
old value.

**Required:** A derived patch records what it was authored against. A changed or missing base is a named conflict and
applies nothing.

**Evidence:** `+docs/hot-sync/file-reconciliation.md`, e60e17113

### RC-ENV-09

**Disposition:** improve. Rewriting a whole structured file for one change destroyed comments, order, and unrelated
values.

**Required:** Captured edits become the narrowest semantic patch, and formatting outside changed values survives.

**Evidence:** `tests/test_hot_bidirectional.py::test_distinct_git_and_live_baselines_preserve_formatting`,
`tests/test_hot_churn.py::test_yaml_indentation_is_not_treated_as_formatting`

## Variables And Secrets

### RC-VAR-01

**Disposition:** preserve. An unset value substituted as empty text produced a valid-looking configuration that silently
took a default.

**Required:** A missing variable, secret, or instance value fails preparation and names the file and variable. Never
substitute an empty string.

**Evidence:** ba671e6aa, `tests/test_hot_sync.py::test_unset_environment_lookup_fails_the_build`

### RC-VAR-02

**Disposition:** improve. Values that exist only in the running container, such as its port, were resolved from the
synchroniser's environment.

**Required:** Instance-specific values are resolved for the owning instance by a defined mechanism, identically for
deployment and capture.

**Evidence:** ba671e6aa, `tests/test_hot_sync.py::test_container_values_win_over_the_service_environment`

### RC-VAR-03

**Disposition:** improve. One unresolvable value could fail every file of a server during synchronisation.

**Required:** Deployment fails closed. Capture holds back only the affected paths, leaves their live content alone, and
reports them.

**Evidence:** `tests/test_hot_sync.py::test_held_back_files_keep_their_live_content`, `tests/runvars_test.sh`

### RC-VAR-04

**Disposition:** preserve. A live file read back into source control carries the resolved credential.

**Required:** Capture restores each placeholder from the exact template and rendered pair before content leaves the
agent, even after the plugin reorders or reformats the file.

**Evidence:** `tests/test_hot_bidirectional.py::test_reordered_and_reformatted_file_still_preserves_placeholders`

### RC-VAR-05

**Disposition:** preserve. When a protected field could not be matched unambiguously, publishing it risked disclosing a
rotated secret.

**Required:** Ambiguous or duplicated protected fields are held, never guessed. A resolved secret found outside its
position holds the file.

**Evidence:** `tests/test_hot_bidirectional.py::test_resolved_value_outside_its_structure_is_deferred`,
`tests/test_hot_bidirectional.py::test_ambiguous_duplicate_key_is_deferred`

### RC-VAR-06

**Disposition:** preserve. A changed protected value blocked the whole file, so unrelated edits never reached the
source.

**Required:** Restore an unambiguous placeholder and publish the unrelated changes. Report that the live value diverged.

**Evidence:** c9c307002, `tests/test_hot_bidirectional.py::test_drifted_protected_value_publishes_unrelated_edits`

### RC-VAR-07

**Disposition:** preserve. Replacing every occurrence of a short or empty resolved value corrupted unrelated text.

**Required:** Protection is positional, per substitution. Never search and replace secret values across a document.
Empty substitutions round-trip.

**Evidence:** 7f00027d0, ab2530c8e,
`tests/test_hot_bidirectional.py::test_short_shared_resolved_value_is_not_treated_as_global_marker`

### RC-VAR-08

**Disposition:** preserve. A stored template and rendering that no longer aligned blocked a file permanently.

**Required:** An unusable capture baseline is rebuilt from the active release, and held changes are re-evaluated without
another edit.

**Evidence:** 8986a549d, `tests/test_hot_bidirectional.py::test_deferred_publication_is_reconsidered_and_pair_repaired`

### RC-VAR-09

**Disposition:** preserve. Loosely typed stored values changed text such as leading zeros or words that look like
booleans.

**Required:** Variable and secret values are exact strings through storage, display, editing, and substitution.

**Evidence:** `+docs/runvars-management.md`, `tests/runvars_test.sh`

### RC-VAR-10

**Disposition:** preserve. The same key defined as plaintext and as a secret at one level gave an arbitrary result.

**Required:** One definition per name in one layer, enforced by storage. A more specific layer replaces the whole
definition.

**Evidence:** 93e483cca, `tests/test_server_validation.py::test_rejects_duplicate_definitions_in_one_level`

### RC-VAR-11

**Disposition:** improve. Agents and tools that read configuration files saw credentials.

**Required:** Provide a redacted view and reference-based editing in the API and CLI. Unclassifiable content is redacted
or refused, never shown raw.

**Evidence:** `+docs/safe-files.md`, `tests/runvars_test.sh`

### RC-VAR-12

**Disposition:** preserve. A multi-file secret edit interrupted part way can leave stores half written, and a stale
export can overwrite newer values.

**Required:** Bulk secret changes are atomic, reject a stale base, and offer a dry run that reports structure without
values.

**Evidence:** `+docs/runvars-management.md`, `tests/runvars_test.sh`

### RC-VAR-13

**Disposition:** preserve. Diagnostics for a failed substitution could print the value that failed.

**Required:** Errors, logs, events, and status name variables and paths only. Input records hold names, never values.

**Evidence:** `tests/runvars_test.sh`, `tests/deployment_reuse_test.sh`

## Assets

### RC-AST-01

**Disposition:** preserve. A reference committed before its object was durably stored would leave an unavailable
deployment.

**Required:** Content is uploaded and its digest and size verified before any entry, release, or manifest can reference
it.

**Evidence:** `tests/test_hot_assets.py::test_publish_commits_only_the_pointer_after_upload`, `+docs/storage-policy.md`

### RC-AST-02

**Disposition:** preserve. Importing any matching binary found on a server would pull in downloads nobody had chosen.

**Required:** Extension or policy match alone never adopts content. Adoption needs an approved rule or a user decision.

**Evidence:** `+docs/hot-sync/asset-tracking.md`,
`tests/test_hot_bidirectional.py::test_matching_extension_alone_is_not_enough`

**Covered by:** `TestNewFilesAreAdopted` and `TestCandidatesSayWhyTheyStay` in `internal/control/loop`

### RC-AST-03

**Disposition:** preserve. Copying a shared artefact into a child scope created two copies that drifted and shadowed
each other.

**Required:** Do not create a child entry whose content equals the inherited one, and show when an override shadows it.

**Evidence:** `tests/test_hot_assets.py::test_inherited_destination_is_not_adopted_again`

### RC-AST-04

**Disposition:** preserve. An operator deleted a running binary to upload its replacement, and the deletion was
published in between.

**Required:** A live deletion is observed for a grace period and checked against disk again before it becomes a draft. A
replacement cancels it.

**Evidence:** 761d7e39a, `tests/test_hot_assets.py::test_replacement_across_polls_supersedes_pending_deletion`

**Covered by:** `TestFileIsMissingAfterMinute` and `TestReplacedAssetNamesItsSuccessor` in `internal/agent`,
`TestRenamedVersionIsOneProposal` in `internal/control/loop`

### RC-AST-05

**Disposition:** preserve. A restart inside that period restored the old content and cancelled the deletion the operator
intended.

**Required:** Deletion intent is durable, and only different content supersedes it.

**Evidence:** 94b8e289c, `tests/test_hot_assets.py::test_restart_restoring_deleted_content_keeps_pending_deletion`

### RC-AST-06

**Disposition:** preserve. A renamed source was treated as a removal and the deployed binary was deleted.

**Required:** Retirement is decided from the resolved destination paths of both releases, never from a change to the
entry.

**Evidence:** 28f0d2faa, `tests/test_hot_assets.py::test_active_environment_variant_rename_keeps_deployed_output`

### RC-AST-07

**Disposition:** preserve. A binary that merely lagged a newer committed version was treated as a local edit and split
shared content.

**Required:** Live content that matches an earlier release is stale, not edited. It is never captured as a change.

**Evidence:** 09d9719b4, `tests/test_hot_assets.py::test_stale_live_binary_does_not_split_shared_source`

### RC-AST-08

**Disposition:** preserve. A binary captured before a restart could be republished over a newer upload.

**Required:** Every captured observation carries its base and time. A newer observation discards the older capture.

**Evidence:** `tests/test_hot_assets.py::test_newer_upload_discards_the_captured_startup_binary`

### RC-AST-09

**Disposition:** improve. Garbage collection could not prove that an older release no longer needed an object.

**Required:** Collect only objects that no retained release, draft, instance, or operation references, after a grace
period.

**Evidence:** `tests/test_hot_assets.py::test_only_superseded_development_objects_are_candidates`,
`tests/test_hot_assets.py::test_grace_period_protects_recent_objects`

### RC-AST-10

**Disposition:** improve. Binaries replaced under a running process are unsafe to load.

**Required:** Files that need a restart are applied only with the application stopped, and are shown as pending until
then.

**Evidence:** `+docs/hot-sync/asset-tracking.md`

### RC-AST-11

**Disposition:** preserve. A staged plugin update folder let an older copy replace the released build at the next start.

**Required:** Account for application self-update directories: quarantine copies that would downgrade a managed file and
keep genuinely newer ones.

**Evidence:** ecdd4367c, `tests/test_runtime_plugins.py::test_copy_matching_historical_deployment_is_quarantined`

### RC-AST-12

**Disposition:** preserve. A directory tracked as one asset could lose unrelated members on a partial update.

**Required:** Members of a tree asset change individually, a missing live member is not a deletion, and a failed upload
keeps them all pending.

**Evidence:** `tests/test_hot_authored.py::test_missing_member_is_not_published`

## Staging And Promotion

### RC-DEP-01

**Disposition:** preserve. Partially assembled trees must not become candidates for activation.

**Required:** Nothing live changes until a complete staged tree has verified and is durably marked ready.

**Evidence:** `+docs/deployment-lifecycle.md`, `tests/lkg_test.sh`

### RC-DEP-02

**Disposition:** preserve. An interrupted promotion leaves a mixture of two releases that the application can start on.

**Required:** Journal promotion, make every step repeatable, and finish or reverse it before the application can start,
even if the provider restarts it first.

**Evidence:** `+docs/deployment-lifecycle.md`, `image/modules/recovery.sh`

### RC-DEP-03

**Disposition:** preserve. Timestamps and metadata can report files as unchanged when their content differs.

**Required:** Decide reuse and copying by digest, size, and mode. A reused tree is verified in full.

**Evidence:** `tests/deployment_reuse_test.sh`, `+docs/deployment-lifecycle.md`

### RC-DEP-04

**Disposition:** preserve. A live file sharing an inode with a cached tree lets the application rewrite Runtime's
evidence.

**Required:** Live files never share storage with caches or release trees, and staging steps replace files instead of
writing through links.

**Evidence:** `tests/deployment_reuse_test.sh`,
`tests/test_runtime_text.py::test_staging_does_not_write_through_hard_links`

### RC-DEP-05

**Disposition:** preserve. Executable bits lost in copying leave start scripts that cannot run.

**Required:** The manifest records the mode, and promotion restores it even when content is unchanged.

**Evidence:** `tests/deployment_reuse_test.sh`, cb43afaca

### RC-DEP-06

**Disposition:** preserve. Concurrent deployment, synchronisation, and tooling processes can write the same files.

**Required:** One operation or capture owns an instance filesystem at a time, with a lock the operating system releases
on process death.

**Evidence:** `tests/test_hot_sync.py::test_server_lock_is_exclusive`, `image/modules/common.sh`

### RC-DEP-07

**Disposition:** preserve. A path through a symbolic link or parent traversal can write outside the server directory.

**Required:** Validate every destination immediately before writing, for deletion and backup as well as copy.

**Evidence:** `tests/test_hot_sync.py::test_symlinked_parent_is_rejected`,
`tests/test_hot_sync.py::test_traversal_is_rejected`

### RC-DEP-08

**Disposition:** improve. Unresolved placeholders and invalid values were found only when a server started.

**Required:** Validate the resolved result of every affected target at publication or release creation and report all
faults together.

**Evidence:** `tests/test_server_validation.py::test_flags_published_files_that_startup_would_reject`,
`tests/test_server_validation.py::test_publication_validation_evaluates_changes_together`

### RC-DEP-09

**Disposition:** improve. Deployment switched off on one server hid how far it had moved from its source.

**Required:** Desired release, confirmed release, and drift are always visible, including for paused targets.

**Evidence:** `+docs/runtime-improvements.md`

## Recovery And Rollback

### RC-REC-01

**Disposition:** preserve. An incomplete or unverified deployment must never be eligible as the fallback.

**Required:** Last known good is set only after verification and readiness, and is verified again before use.

**Evidence:** `tests/lkg_test.sh`

### RC-REC-02

**Disposition:** preserve. A silent fallback makes a failed release look like a successful one.

**Required:** A rollback reports the failure, its stage, and the release now active. Without a verified fallback the
instance stays stopped.

**Evidence:** `+docs/deployment-lifecycle.md`, `image/modules/recovery.sh`

### RC-REC-03

**Disposition:** preserve. Retention that prunes by count alone can remove trees that recovery still needs.

**Required:** Active, previous, and last known good trees are exempt from count and age limits.

**Evidence:** `tests/deployment_retention_test.sh`, `+docs/deployment-lifecycle.md`

### RC-REC-04

**Disposition:** preserve. An overwrite without a recoverable copy loses an operator's edit.

**Required:** Back up live content before overwriting or deleting it, abort that change if the backup fails, and keep a
minimum age and count.

**Evidence:** `tests/test_hot_sync.py::test_backup_failure_prevents_overwrite`, `+docs/configuration-backups.md`

### RC-REC-05

**Disposition:** improve. Restoring a backup meant copying files by hand on the machine.

**Required:** Offer listing, comparison, and restore through the API as an authorised, audited operation. Treat backups
as sensitive.

**Evidence:** `+docs/configuration-backups.md`

### RC-REC-06

**Disposition:** preserve. Startup deployment overwrote an edit before synchronisation had observed it.

**Required:** Capture or durably record live divergence before promotion changes the file, so a restart cannot race
capture away.

**Evidence:** d231778b9,
`tests/test_hot_bidirectional.py::test_startup_deployment_recovers_an_unobserved_configuration_edit`

### RC-REC-07

**Disposition:** preserve. A recovered edit was published while the live file still held restored older content, and was
later lost.

**Required:** An accepted captured change must reach the instance, and the baseline advances only when live content
matches it.

**Evidence:** 9b5bb0eb7, `tests/test_hot_bidirectional.py::test_published_recovered_edit_replaces_restored_live_content`

### RC-REC-08

**Disposition:** preserve. An application must still restart when the source host or content store is unreachable.

**Required:** Instances keep running and can restart from verified local state without the control plane or content
store.

**Evidence:** `tests/source_test.sh`, `+docs/deployment-lifecycle.md`

## Ownership

### RC-OWN-01

**Disposition:** preserve. Mirroring a source tree onto a server deletes worlds, databases, and logs.

**Required:** Delete only paths owned by a previous release or named by an explicit, reviewed removal rule.

**Evidence:** `tests/promotion_test.sh`, `+docs/deployment-lifecycle.md`

### RC-OWN-02

**Disposition:** preserve. A release start overwrote configuration that had been changed live and not yet published.

**Required:** A live file that differs from both the outgoing and incoming release is kept or deferred until capture or
a user resolves it.

**Evidence:** ecdd4367c, `tests/test_hot_sync.py::test_backup_tree_records_configuration_edits_for_recovery`

### RC-OWN-03

**Disposition:** improve. Silently preserving local files let a server run an old build after a release, and publish
stale configuration back.

**Required:** A preserved path is a prominent deployment result, and a user can choose the release version per path or
per deployment.

**Evidence:** `+docs/runtime-improvements.md`

### RC-OWN-04

**Disposition:** preserve. A locally added or renamed plugin was deleted by the next restart.

**Required:** An unowned addition is left alone. A rule that removes unowned files is explicit, visible, and never the
default.

**Evidence:** d231778b9, `tests/test_hot_sync.py::test_backup_tree_preserves_new_and_renamed_plugins`

### RC-OWN-05

**Disposition:** preserve. An absent managed binary was preserved as if the operator had deleted it, leaving a broken
installation.

**Required:** Promotion restores a managed file that the incoming release contains, unless a durable deletion intent
covers it.

**Evidence:** 28f0d2faa, `tests/test_hot_sync.py::test_backup_tree_restores_a_binary_missing_from_live`

### RC-OWN-06

**Disposition:** improve. Retired files with no ownership record accumulate until someone writes a delete list.

**Required:** Offer an explicit, previewed removal for unowned paths. It can never match world data, databases, or logs.

**Evidence:** `image/modules/rundelete.sh`, `+docs/deployment-lifecycle.md`

## Loop Reconciliation

### RC-LOOP-01

**Disposition:** preserve. Files that the application generates must not look like candidate changes.

**Required:** Capture only paths that have a source entry, resolve to that instance, and are allowed by policy, minus
fixed safety exclusions.

**Evidence:** `tests/test_hot_bidirectional.py::test_unmanaged_live_files_are_never_considered`,
`+docs/hot-sync/sync-scope.md`

**Covered by:** `TestLoopImport` in `test/e2e`, in which unmanaged files only ever become candidates

### RC-LOOP-02

**Disposition:** preserve. A broad policy pattern can match world data, databases, logs, or credentials.

**Required:** Safety exclusions are enforced in code and no policy can override them.

**Evidence:** `+docs/hot-sync/sync-scope.md`, `tooling/python/runtime_hot_rules.py`

### RC-LOOP-03

**Disposition:** preserve. A stale live copy that is only behind the source can be written back over newer content.

**Required:** Compare live, source, and last synchronised baselines separately. Unchanged live content never overwrites
source.

**Evidence:** `tests/test_hot_bidirectional.py::test_unchanged_stale_live_does_not_overwrite_git`

### RC-LOOP-04

**Disposition:** improve. When both sides changed, live content won and discarded the source change.

**Required:** Merge separate paths and return same-path changes as conflicts. Neither side wins without a user or a
declared policy.

**Evidence:** `+docs/hot-sync/file-reconciliation.md`,
`tests/test_hot_bidirectional.py::test_simultaneous_edit_uses_original_placeholder_baseline`

**Covered by:** `TestLoopAgents/scenarios/patches` in `test/e2e`, `TestSourceAndLiveChangeDifferentKeys` in
`internal/control/loop`

### RC-LOOP-05

**Disposition:** preserve. An edit to an inherited file on one server must not change it for every server that inherits
it.

**Required:** A live edit to inherited content becomes an application-level override. Promoting it to a shared scope is
a separate authorised action.

**Evidence:** `tests/test_hot_bidirectional.py::test_shared_live_edit_creates_server_local_override`

**Covered by:** `TestLoopAgents/scenarios/patches` in `test/e2e`, `TestEditKeepsInheritance` in `internal/control/loop`

### RC-LOOP-06

**Disposition:** preserve. A live deletion is ambiguous between removing an override, hiding an inherited file, and
removing it for all.

**Required:** Removing a local override restores the inherited file. Deleting a purely inherited file creates an
exclusion for that application only.

**Evidence:** `tests/test_hot_bidirectional.py::test_local_override_deletion_restores_inherited_content`,
`tests/test_hot_bidirectional.py::test_inherited_config_deletion_publishes_scoped_exclusion`

### RC-LOOP-07

**Disposition:** preserve. A configuration file removed from the source must not vanish from a running server.

**Required:** Loop never deletes live configuration. Removal happens at deployment under the ownership rules.

**Evidence:** `+docs/hot-sync/outbound-publishing.md`

### RC-LOOP-08

**Disposition:** preserve. The synchroniser's own writes can be detected as operator edits and published back.

**Required:** Writes by Runtime update the baseline and never create a draft.

**Evidence:** `tests/test_hot_bidirectional.py::test_daemon_write_does_not_create_an_outgoing_commit`

**Covered by:** `TestLoopAgents/scenarios/live` in `test/e2e`, in which two edits on two running instances lead to two
revisions

### RC-LOOP-09

**Disposition:** preserve. A file read while still being written produces a truncated or invalid change.

**Required:** Debounce and require stable content, and confirm the digest again when the draft is created.

**Evidence:** `+docs/hot-sync/sync-scope.md`, `+docs/discovery-feed.md`

### RC-LOOP-10

**Disposition:** preserve. A source-authoritative server must not influence shared content.

**Required:** Each target has a two-way, source-only, or off policy. Changing it discards captured state and rebuilds
the baseline before capture resumes.

**Evidence:** `tests/test_hot_bidirectional.py::test_switching_back_to_bidirectional_reconciles_before_publishing`,
`tests/test_hot_bidirectional.py::test_repository_mode_never_splits_a_shared_source`

### RC-LOOP-11

**Disposition:** preserve. Malformed policy or instance state must not be read as permission to write.

**Required:** Missing, unrecognised, or malformed state disables capture and application for that target and reports
why.

**Evidence:** `tests/test_hot_bidirectional.py::test_malformed_state_fails_closed`,
`tests/test_hot_bidirectional.py::test_invalid_policy_fails_closed_with_a_diagnostic`

### RC-LOOP-12

**Disposition:** improve. Several hosts could be configured to publish one environment, and resolving that by hostname
would be arbitrary.

**Required:** The control plane assigns at most one publisher per shared intent and treats divergent replicas as a
conflict.

**Evidence:** `tests/test_hot_bidirectional.py::test_conflicting_entry_modes_freeze_environment`

**Covered by:** `TestLoopAgents/scenarios/instances` in `test/e2e`, `TestInstancesAgreeOrDiverge` in
`internal/control/loop`

### RC-LOOP-13

**Disposition:** introduce. An edit of one key that is stored as a copy of the whole file stops every later change of the
inherited file.

**Required:** An edit in a format with semantic patches becomes operations for the changed keys only. A whole file is
written only if the destination already has one, policy asks for files, or the format has no patches. Anything else is
held.

**Covered by:** `TestEditKeepsInheritance`, `TestSourceAndLiveChangeDifferentKeys`, `TestUnsupportedDocumentsAreHeld`,
and `TestWholeFiles` in `internal/control/loop`

### RC-LOOP-14

**Disposition:** introduce. An override that repeats the inherited value hides later changes of it.

**Required:** An operation is removed when a live edit returns its key to the inherited value, and the entry when no
operation is left. Operations that the edit does not concern stay.

**Covered by:** `TestRestoredValueInheritsAgain`, `TestDeletedNullAndRestoredKeysDiffer`, and `TestEnvironmentPatchDecides`
in `internal/control/loop`, `TestAmendPatch` in `internal/patch`

### RC-LOOP-15

**Disposition:** introduce. Editing a file again before the next deployment looks like a conflict with the source that the
first edit led to.

**Required:** A later edit is compared with the published one before it. A change of the source by anybody else is still
a conflict.

**Covered by:** `TestLaterEditContinuesAnEarlierOne` in `internal/control/loop`

### RC-LOOP-16

**Disposition:** introduce. A revision that names a binary before its bytes are stored cannot be deployed, and a plugin
update under a new file name leaves two versions in the folder.

**Required:** Nothing refers to a changed binary before asset storage has verified it. A failed upload holds back only
its own file. A renamed version replaces the old one in a single change, which is always proposed.

**Covered by:** `TestBinaryBecomesAnAssetOnceItHasArrived`, `TestFailedUploadHoldsBackOnlyItsOwnFile`,
`TestDivergentBinariesAreNotUploaded`, and `TestRenamedVersionIsOneProposal` in `internal/control/loop`

### RC-LOOP-17

**Disposition:** introduce. A new installation floods the configuration with files, a file that somebody removed or
dismissed returns from a live machine, or a new file carries a credential into a revision.

**Required:** Policy must ask for adoption in a named environment or instance. Large batches, formerly managed and
dismissed paths, differing content, and files with credentials wait for a person, with the reason shown.

**Contract:** [Automatic adoption](loop-synchronisation.md#automatic-adoption)

**Covered by:** `TestNewFilesAreAdopted`, `TestCandidatesSayWhyTheyStay`, `TestManyNewFilesNeedAPerson`,
`TestPersonKeepsTheirFile`, and `TestAdoptionNeverNamesASecret` in `internal/control/loop`, and `TestLoopAdoptsFiles` in
`test/e2e`

### RC-LOOP-18

**Disposition:** introduce. Reloading through a validation hook reloads everything after every change, and reloading
whatever a publisher named reloads parts whose files never arrived.

**Required:** A change hook runs only for files that the agent really wrote or removed on that instance, once for each
application of them, and only while the same process continues. A failed or interrupted hook stays pending.

**Covered by:** `TestChangeHooksRunForTheFilesReallyWritten`, `TestAFailedChangeHookKeepsTheFiles`, and
`TestAnInterruptedChangeHookRunsAgainOnlyWhenRepeatable` in `internal/agent`

**Contract:** [Change hooks](deployment-rollouts.md#change-hooks)

### RC-LOOP-19

**Disposition:** introduce. Putting the previous files back leaves an application that had loaded the new ones on them.

**Required:** When files return, the hooks that had begun run once more as the previous release defines them.

**Covered by:** `TestAChangeHookCanReturnThePreviousFiles` in `internal/agent`

**Contract:** [Change hooks](deployment-rollouts.md#change-hooks)

## Publication And Conflicts

### RC-PUB-01

**Disposition:** preserve. Changes that skip other checks can publish a configuration that cannot start.

**Required:** Every publication, from any source, resolves and validates all affected targets as one change set.

**Evidence:** `tests/test_hot_validation.py::test_invalid_edit_is_captured_blocked_persisted_and_reported`

### RC-PUB-02

**Disposition:** preserve. A blocked change must neither stop unrelated valid changes nor be dropped.

**Required:** Hold an invalid change durably with its reason, publish independent changes, and revalidate when its
inputs change.

**Evidence:** `tests/test_hot_validation.py::test_unrelated_valid_changes_publish_while_blocked_change_remains`

### RC-PUB-03

**Disposition:** preserve. A concurrent publisher's change can be overwritten by one built on an older source.

**Required:** Publish against a base revision and conflict when any affected path changed, whatever kind of entry
changed it.

**Evidence:** e60e17113, `tests/test_hot_bidirectional.py::test_concurrent_host_publication_retries_without_echo`

### RC-PUB-04

**Disposition:** preserve. An edit captured during a publication could be acknowledged along with the older one and
lost.

**Required:** Acknowledge exactly the observation that was published. A newer observation stays pending.

**Evidence:** 58ea1dbbb, `tests/test_hot_publication.py::test_stalled_push_never_blocks_capture_and_keeps_newer_edits`

### RC-PUB-05

**Disposition:** preserve. A request that timed out after succeeding can produce a second publication.

**Required:** Publication is idempotent. Content already present is recorded as converged without an empty revision.

**Evidence:** fd1f01c1a, `tests/test_hot_publication.py::test_ambiguous_push_outcome_converges_without_a_second_commit`

### RC-PUB-06

**Disposition:** preserve. Pending changes can vanish on restart or during a network fault.

**Required:** Persist pending changes before attempting publication, and do not consume retries while the remote end is
unreachable.

**Evidence:** 4020956e3, `tests/test_hot_bidirectional.py::test_pending_change_survives_restart`,
`tests/test_hot_publication.py::test_remote_outage_defers_new_publication_without_attempts`

**Covered by:** `TestLoopAgents/interruption` in `test/e2e`

### RC-PUB-07

**Disposition:** preserve. A late publication can revive a source that was removed or excluded in the meantime.

**Required:** Check eligibility and the source's existence again at publication, and drop pending changes that were
reverted.

**Evidence:** `tests/test_hot_bidirectional.py::test_publish_never_creates_a_missing_source`,
`tests/test_hot_bidirectional.py::test_pending_file_excluded_by_new_policy_is_not_published`

### RC-PUB-08

**Disposition:** improve. Automated publications were hard to attribute and review.

**Required:** Record actor, instance, source environment, base revision, and affected paths on every automated revision.

**Evidence:** `tests/test_hot_bidirectional.py::test_commit_message_and_identity`

## Churn

### RC-CHN-01

**Disposition:** preserve. An application rewrites a timestamp, escaping, or order on every start and each rewrite was
published.

**Required:** Compare structured documents by value. A formatting-only rewrite creates no draft, drift alert, or
override.

**Evidence:** 92933a0d7, `tests/test_hot_churn.py::test_rewrite_is_never_published`

### RC-CHN-02

**Disposition:** preserve. Suppressing formatting noise by ignoring whitespace would hide a real change in indentation.

**Required:** Equivalence is format-aware, and a mixed change keeps the substantive part.

**Evidence:** `tests/test_hot_churn.py::test_yaml_indentation_is_not_treated_as_formatting`

### RC-CHN-03

**Disposition:** improve. Live state stored inside configuration was published repeatedly, and quarantining whole files
would hide real edits.

**Required:** Volatile values are excluded only by a reviewed rule naming a key path, with a reason. Whole files cannot
be expressed.

**Evidence:** `tests/test_hot_churn.py::test_listed_path_activates_at_threshold_and_others_sync_both_ways`

### RC-CHN-04

**Disposition:** preserve. A suppressed value that is forgotten leaves source and live permanently different.

**Required:** Suppression is visible, persists across restarts, expires after quiet, and then captures the latest value.

**Evidence:** `tests/test_hot_churn.py::test_quiescence_publishes_latest_value_without_another_edit`

### RC-CHN-05

**Disposition:** preserve. A rule that cannot isolate its value must not protect more than was intended.

**Required:** An inapplicable rule warns and synchronises normally. Invalid rules are rejected before they take effect.

**Evidence:** `tests/test_hot_churn.py::test_path_inside_a_coarser_region_is_skipped`,
`tests/test_hot_churn.py::test_invalid_rules_are_rejected`

### RC-CHN-06

**Disposition:** preserve. Unchanged held files and liveness timestamps produced a log line or a large status write
every cycle.

**Required:** Record state changes once per content and reason, keep liveness separate from state, and summarise
sparsely.

**Evidence:** 28ce7181f, 3c935c9cc, `tests/test_hot_bidirectional.py::test_unchanged_hold_warns_once`

## Destructive-Change Protection

### RC-GRD-01

**Disposition:** preserve. A wiped or partly mounted volume looks like a request to delete everything.

**Required:** Compare a proposed change set with the last healthy inventory and suspend capture on wipes, missing
identity markers, or large losses.

**Evidence:** `tests/test_hot_guard.py::test_full_volume_wipe_suspends_without_publishing`,
`tests/test_hot_guard.py::test_partial_directory_wipe_suspends`

**Covered by:** `TestLoopAgents/scenarios/loss` in `test/e2e`, `TestLossesSuspendPublication` in
`internal/control/loop`, `TestLargeLossAwaitsControlPlane` and `TestSuspensionAndWipePreventRestoration` in
`internal/agent`

### RC-GRD-02

**Disposition:** preserve. Staggered deletions, restarts, and partial publication can slip under a per-scan threshold.

**Required:** Accumulate losses over a window in durable state and never advance the healthy anchor to a damaged one.

**Evidence:** `tests/test_hot_guard.py::test_staggered_deletions_suspend_across_restarts`

### RC-GRD-03

**Disposition:** preserve. A suspended server can still have queued deletions and exclusions that publish later.

**Required:** Suspension discards or freezes destructive pending changes, while recovery and deployment continue.

**Evidence:** `tests/test_hot_guard.py::test_suspension_persists_across_daemon_restart`,
`+docs/hot-sync/outbound-publishing.md`

**Covered by:** `TestLoopAgents/scenarios/loss` in `test/e2e`, `TestLossesSuspendPublication` in `internal/control/loop`

### RC-GRD-04

**Disposition:** preserve. A guard with no way through blocks deliberate bulk removal.

**Required:** An authorised, audited, one-off override allows one bulk change, and a verified redeployment resumes
capture.

**Evidence:** `tests/test_hot_guard.py::test_administrative_override_allows_bulk_deletion`,
`tests/test_hot_guard.py::test_recovery_auto_resumes_outbound`

### RC-GRD-05

**Disposition:** preserve. A guard that stops ordinary deletions and renames gets disabled by operators.

**Required:** Thresholds are absolute and proportional, so routine changes pass without interaction.

**Evidence:** `tests/test_hot_guard.py::test_individual_deletion_still_publishes`

### RC-GRD-06

**Disposition:** introduce. An agent that restores files writes them into a volume that is only partly mounted, before
the control plane has seen the loss.

**Required:** An agent restores nothing while a loss reaches the limits of policy and nobody has judged it. It continues
once the suspension ends.

**Covered by:** `TestLoopAgents/scenarios/loss` in `test/e2e`, `TestLargeLossAwaitsControlPlane` in `internal/agent`

## Discovery

### RC-DSC-01

**Disposition:** improve. Generated configuration that should be managed stays invisible to authors.

**Required:** Report unowned candidates for review. Import creates an ordinary draft, and nothing is adopted
automatically by default.

**Evidence:** `+docs/discovery-feed.md`, `tests/test_discovery_feed.py`

**Covered by:** `TestLoopImport` in `test/e2e`

### RC-DSC-02

**Disposition:** improve. Published inspection content was readable by everyone with repository access and stayed in
history.

**Required:** Keep candidate content in access-controlled, expiring storage. Withhold unsupported, binary,
credential-like, or oversized content.

**Evidence:** `tests/test_discovery_scan.py::test_scan_withholds_oversize_and_suppresses_sensitive_names`

**Covered by:** `TestLoopImport` in `test/e2e`, which searches the database, every log, and every response for the
credential

### RC-DSC-03

**Disposition:** preserve. A scan cut short by a budget or a read error can retire candidates that still exist.

**Required:** Partial scans never claim completeness or retire rows they did not examine.

**Evidence:** `tests/test_discovery_retirement.py::test_partial_sweep_without_instance_evidence_keeps_rows_stale`

### RC-DSC-04

**Disposition:** preserve. One noisy directory exceeded feed bounds and stopped every update.

**Required:** Bound rows and bytes per instance, name the largest contributors, and back off on failures that retrying
cannot fix.

**Evidence:** a7fe5a69c, `tests/test_discovery_daemon.py::test_too_many_rows_fail_once_back_off_and_recover`

## Sensitive Values

### RC-SEN-01

**Disposition:** introduce. A webhook address, a nested database password, or a simple password such as `minecraft` is
captured from a live file and appears in a preview, revision, or log.

**Required:** Recognise it by name, section, address, or format before it leaves the machine, and withhold or replace it
there.

**Contract:** [Detection](sensitive-values.md#detection)

### RC-SEN-02

**Disposition:** introduce. Names such as `password-min-length`, `tokenizer`, and `keyboard` are taken for credentials,
so people switch the protection off.

**Required:** Weigh names together with their values, and let an administrator correct one key without weakening the
rest.

**Contract:** [Detection policies](sensitive-values.md#detection-policies)

### RC-SEN-03

**Disposition:** introduce. A finding, error, or audit record describes a credential closely enough to guess it, for
example through an unkeyed digest of a file that holds one short password.

**Required:** Report place, kind, and confidence only, and key such digests on the machine.

**Contract:** [Rules for every path](sensitive-values.md#rules-for-every-path)

### RC-SEN-04

**Disposition:** introduce. Discovery leaves out every file that mentions a database, or adopts the files in which a
database stores its data.

**Required:** Adopt connection settings with their credentials as secrets, and leave out stored data.

**Contract:** [Adopting credentials](sensitive-values.md#adopting-credentials)

### RC-SEN-05

**Disposition:** introduce. A credential adopted from one server replaces a secret that other applications share, or
takes over a variable that happens to have the same name.

**Required:** Give names deterministically, never take over another definition, and hold changes to shared secrets.

**Contract:** [Adopting credentials](sensitive-values.md#adopting-credentials)

**Covered by:** `TestTakenNamesGetASuffix` and `TestChangedCredentialsRotateTheirSecret` in `internal/control/loop`

### RC-SEN-06

**Disposition:** introduce. A new secret version reaches running applications before its proposal is approved.

**Required:** Stage the version and create it only in the transaction that publishes the change.

**Contract:** [Adopting credentials](sensitive-values.md#adopting-credentials)

**Covered by:** `TestProposedCredentialsStayStaged`, `TestReplacedCredentialsAreErased`, and
`TestLiveCredentialsBecomeSecrets` in `internal/control/loop`

### RC-SEN-07

**Disposition:** introduce. A script or a stale dialog turns secrets into plaintext that nobody confirmed.

**Required:** Refuse the conversion without a confirmation for exactly these entries, versions, and this caller.

**Contract:** [Conversion](sensitive-values.md#conversion)

### RC-SEN-08

**Disposition:** introduce. A bulk conversion fails halfway and leaves references without a definition, or a variable
and a secret both in use.

**Required:** Convert everything in one transaction, or nothing, and keep the resolved files identical.

**Contract:** [Conversion](sensitive-values.md#conversion)

### RC-SEN-09

**Disposition:** introduce. A converted variable is considered safe although earlier revisions still show its value.

**Required:** Count and name the places where the plaintext remains, and recommend a new value.

**Contract:** [Conversion](sensitive-values.md#conversion)

### RC-SEN-10

**Disposition:** introduce. Somebody maps a live credential to a secret that they may use but not read, and the answer
tells them whether their guess was right.

**Required:** Never fetch the live value for a mapping, never open the secret, and say only that the values may differ.

**Contract:** [Decisions about one credential](sensitive-values.md#decisions-about-one-credential)

### RC-SEN-11

**Disposition:** introduce. A decision about a credential applies to another value than the one that was looked at, or
takes effect after its author lost the permission.

**Required:** Bind each decision to the digest of the change, and repeat every check when the value has arrived.

**Contract:** [Decisions about one credential](sensitive-values.md#decisions-about-one-credential)

### RC-SEN-12

**Disposition:** introduce. Adopting one changed value replaces a secret that other applications use as well, and nobody
was told.

**Required:** Name the other uses, require a confirmation that depends on them, and refuse it once they have changed.

**Contract:** [Decisions about one credential](sensitive-values.md#decisions-about-one-credential)

### RC-SEN-13

**Disposition:** introduce. After one credential of a file became a secret, the file counts as a conflict, so that the
next credential cannot be decided before a deployment.

**Required:** Compare the versions of the file as templates once a decision has made it one.

**Contract:** [Decisions about one credential](sensitive-values.md#decisions-about-one-credential)

## Providers And Inventory

### RC-PRV-01

**Disposition:** preserve. No answer from the container engine can be indistinguishable from no containers.

**Required:** A failed or partial observation is reported as unknown. It never removes instances or implies that they
stopped.

**Evidence:** `tests/test_hot_sync.py::test_state_probe_distinguishes_no_containers_from_no_answer`,
`tests/test_hot_inventory.py::test_incomplete_response_is_unknown`

### RC-PRV-02

**Disposition:** preserve. One container disappearing during a bulk query can fail the whole observation.

**Required:** Tolerate the disappearance of one instance and report the rest.

**Evidence:** `tests/test_hot_sync.py::test_state_probe_survives_a_container_that_disappeared`

### RC-PRV-03

**Disposition:** preserve. Cached inventory must not be trusted without limit after its source fails.

**Required:** Cached state has a freshness window and bounded grace, is tied to its origin, and then fails closed.

**Evidence:** `tests/test_hot_inventory.py::test_cache_expires_after_stale_grace`,
`tests/test_hot_inventory.py::test_cache_from_another_endpoint_is_ignored`

### RC-PRV-04

**Disposition:** improve. Deployment switches lived in the container environment and were recorded only at the next
start.

**Required:** The control plane owns these settings per target and an agent applies them without restarting the
application.

**Evidence:** `+docs/hot-sync/+overview.md`,
`tests/test_hot_bidirectional.py::test_disabled_deployment_never_synchronises`

### RC-PRV-05

**Disposition:** preserve. Small containers run out of memory when too much of the limit is given to the heap.

**Required:** Workload definitions distinguish the container limit from process memory and reject implausible values
before placement.

**Evidence:** a14078f5e, `tests/memory_test.sh`

## Failure Isolation And Reporting

### RC-ISO-01

**Disposition:** preserve. One malformed entry or failing upload can hold back every other change.

**Required:** Isolate failures by item and target. Deterministic faults stop retrying, and transient ones back off with
a bound.

**Evidence:** `tests/test_hot_bidirectional.py::test_deterministic_pending_entry_does_not_block_valid_entries`,
`tests/test_hot_assets.py::test_failing_asset_does_not_block_other_changes`

### RC-ISO-02

**Disposition:** preserve. A slow or hung remote stopped local capture, restoration, and heartbeats.

**Required:** Remote work is bounded by timeouts, ends its whole process tree, and runs apart from reconciliation and
heartbeats.

**Evidence:** e35722ecc, `tests/test_hot_remote.py::test_hanging_remote_does_not_block_capture_or_heartbeat`

### RC-ISO-03

**Disposition:** preserve. A migration job that staged nothing reported progress every cycle and starved other work.

**Required:** A job that cannot progress reaches a terminal state, and no job class can starve another.

**Evidence:** 6b5697216,
`tests/test_hot_bidirectional.py::test_deterministic_migration_failure_is_isolated_from_pending_publication`

### RC-ISO-04

**Disposition:** preserve. Faults stay in host logs until someone looks.

**Required:** Raise a durable condition keyed by what failed, after a threshold, and close it when observation shows
recovery.

**Evidence:** `tests/test_hot_health.py::test_reporter_creates_once_updates_and_closes_on_recovery`

### RC-ISO-05

**Disposition:** improve. Seeing what a deployment preserved, changed, or restored needed shell access to the machine.

**Required:** Operation results carry those paths and counts, the failed stage, and timings, across many instances at
once.

**Evidence:** `+docs/runtime-improvements.md`, `+docs/deployment-lifecycle.md`

### RC-ISO-06

**Disposition:** preserve. An updated agent that cannot start leaves its host unmanaged.

**Required:** A self-update is verified before and after activation, rolls back on failure, and reports the outcome.

**Evidence:** `tests/test_hot_publication.py::test_failed_tooling_update_is_a_health_condition`,
`+docs/hot-sync/deployment.md`

## Disconnection And Governance

These items come from the governance contracts. The reference implementation has no approvals or audit log to provide
evidence, so each cites the section that owns the behaviour in `disconnected-operation.md`.

### RC-GOV-01

**Disposition:** introduce. An agent downloading a large release loses contact, then promotes it hours after the
deployment was cancelled.

**Required:** A promotion or process change may not begin after the lease expires on the agent's own monotonic clock.

**Contract:** [Held operations](disconnected-operation.md#held-operations)

### RC-GOV-02

**Disposition:** introduce. Contact is lost while files are being promoted. Stopping halfway would leave the application
down.

**Required:** Work that has begun completes or rolls back offline, and its outcome is delivered as evidence even if
another attempt was issued. If the operation ended otherwise in the meantime, the contradiction is audited and shown on
the instance.

**Contract:** [Held operations](disconnected-operation.md#held-operations)

### RC-GOV-03

**Disposition:** introduce. A machine restarts during an outage and its applications wait for a control plane that
cannot answer.

**Required:** Instances that should be running start on their active release without contact, after any interrupted
promotion is recovered.

**Contract:** [Continuing and authorising](disconnected-operation.md#continuing-and-authorising)

### RC-GOV-04

**Disposition:** introduce. A database fault makes policy look empty, so a protected change is published without
approval.

**Required:** Unreadable policy or approval state refuses the change with `policy_unavailable` and is distinct from
having no policy.

**Contract:** [Control-plane outages](disconnected-operation.md#control-plane-outages)

### RC-GOV-05

**Disposition:** introduce. An old or altered policy file is placed on an agent to restore a permissive setting.

**Required:** Refuse a bundle with a lower version, another agent's identity, or an invalid signature, keep the previous
one, and record the refusal.

**Contract:** [Retained policy](disconnected-operation.md#retained-policy)

### RC-GOV-06

**Disposition:** introduce. Policy ages past its freshness limit and the agent falls back to permissive defaults.

**Required:** Mandatory restoration continues when policy is stale. Behaviour that is not mandatory becomes observation
only.

**Contract:** [Retained policy](disconnected-operation.md#retained-policy)

### RC-GOV-07

**Disposition:** introduce. A live edit made offline under a direct policy is published after that policy was tightened.

**Required:** Evaluate queued observations against the policy and revision current at reconnection, never the ones in
force at capture.

**Contract:** [Reconnection](disconnected-operation.md#reconnection)

### RC-GOV-08

**Disposition:** introduce. A deployment operation waits for an offline agent while its approval is invalidated, then
runs on reconnection.

**Required:** Check the deployment gate again when the operation is claimed, and hold the deployment if it no longer
passes.

**Contract:** [Reconnection](disconnected-operation.md#reconnection)

### RC-GOV-09

**Disposition:** introduce. A tolerance limit is extended by restarting the agent or moving the machine's clock back.

**Required:** Accumulate elapsed time across restarts and ignore backward clock changes.

**Contract:** [Live changes while offline](disconnected-operation.md#live-changes-while-offline)

### RC-GOV-10

**Disposition:** introduce. An agent stops between acting and recording the action, leaving no trace.

**Required:** Flush an announcement before acting and an outcome afterwards. An announcement without an outcome is
reported as interrupted.

**Contract:** [Evidence journal](disconnected-operation.md#evidence-journal)

### RC-GOV-11

**Disposition:** introduce. A lost acknowledgement makes an agent send the same audit events twice.

**Required:** Identify events by journal and sequence, record each once, and acknowledge a matching repeat.

**Contract:** [Evidence journal](disconnected-operation.md#evidence-journal)

### RC-GOV-12

**Disposition:** introduce. A journal is edited, truncated, or replaced while the agent is offline.

**Required:** Report a changed repeat as an integrity failure, a missing sequence as a gap, and a new journal as
possible loss.

**Contract:** [Evidence journal](disconnected-operation.md#evidence-journal)

### RC-GOV-13

**Disposition:** introduce. A long outage fills the audit journal, and old events are overwritten or the application is
stopped.

**Required:** Stop claiming governed work, keep the oldest events, spend the reserve only on work already begun and
mandatory restoration, count what is lost, and keep applications running.

**Contract:** [Exhaustion](disconnected-operation.md#exhaustion)

### RC-GOV-14

**Disposition:** introduce. The control plane restarts and reissues every lease that expired while it was down.

**Required:** Wait one lease duration after becoming ready before reissuing expired leases.

**Contract:** [Control-plane outages](disconnected-operation.md#control-plane-outages)

### RC-GOV-15

**Disposition:** introduce. A revoked agent reconnects with work, evidence, and observations from its offline period.

**Required:** Refuse all of its requests, leave its applications running, and record the last evidence received from it.

**Contract:** [Reconnection](disconnected-operation.md#reconnection)

### RC-GOV-16

**Disposition:** introduce. A captured or repeated claim response makes an agent run an operation again, or run it
against another instance or release.

**Required:** Accept an operation only for this agent, a new attempt, the named instance, and a manifest matching its
digest. Refuse repeats after a restart too.

**Contract:** [Held operations](disconnected-operation.md#held-operations)

### RC-GOV-17

**Disposition:** introduce. A restart succeeds, its result is lost, and the reissued attempt restarts the application
again.

**Required:** Record effects by operation and return the recorded outcome when a completed operation is reissued.

**Contract:** [Held operations](disconnected-operation.md#held-operations)

### RC-GOV-18

**Disposition:** introduce. A removal is interrupted and reissued after a new instance uses the same location, deleting
its files.

**Required:** Bind removal to the instance and its recorded retention directory, and never act after a newer operation
has completed.

**Contract:** [Held operations](disconnected-operation.md#held-operations)

### RC-GOV-19

**Disposition:** introduce. A strict policy promises shutdown or quarantine, but the provider cannot do it and nothing
says so.

**Required:** Refuse a policy the provider cannot enforce. Without an explicit strict policy, keep the application
running.

**Contract:** [Exhaustion](disconnected-operation.md#exhaustion)
