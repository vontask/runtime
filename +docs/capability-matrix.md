# Capability Matrix

This matrix records what Pterodactyl and Pelican can do and what Vontask Runtime does about each capability. It was
compiled from source code and also records which of their code may be reused. How a provider talks to those panels is in
[`panel-providers.md`](panel-providers.md).

## Annotated Contents

- [Sources](#sources) - **Reference:** The commits that were read, their licences, and the prefixes used as evidence.
- [Classification](#classification) - **Mandatory:** What each status means and when it may be used.
- [Lifecycle and console](#lifecycle-and-console) - **Reference:** Power, readiness, crashes, console, and statistics.
- [Files and SFTP](#files-and-sftp) - **Reference:** File management, transfers, and remote access.
- [Design choices](#design-choices) - **Reference:** Which panel's design Runtime follows for the console, files, and hosting.
- [Definitions and installation](#definitions-and-installation) - **Reference:** Eggs, variables, images, and
  installers.
- [Machines and limits](#machines-and-limits) - **Reference:** Nodes, allocations, limits, networks, and mounts.
- [Backups, databases, and schedules](#backups-databases-and-schedules) - **Reference:** Data and automation.
- [People and access](#people-and-access) - **Reference:** Accounts, subusers, keys, roles, and activity.
- [Integration and administration](#integration-and-administration) - **Reference:** APIs, webhooks, plugins, and
  upkeep.
- [Required additions](#required-additions) - **Mandatory:** Required capabilities that had no roadmap entry.
- [Reusable code](#reusable-code) - **Mandatory:** The decision for each part of Wings and the panels.

## Sources

| Prefix | Source | Version | Commit | Licence |
| --- | --- | --- | --- | --- |
| `P2` | Pterodactyl Panel | `2.0-develop`, after 2.0.0 | `b75bb8801781ba9264b097ddc36a43dcde378e90` | MIT |
| `P1` | Pterodactyl Panel | 1.15.3 | `8fd1225e316c52b2b98a8706e3c35b5ecae01925` | MIT |
| `W` | Pterodactyl Wings | `develop`, after 1.13.6 | `cf6a18628f91a75221d9fc49331d7a3f3a87fd23` | MIT |
| `W1` | Pterodactyl Wings | 1.13.6 | `4ff4cae99a0c84c3823013ec91d381701d232a2d` | MIT |
| `LP` | Pelican Panel | `main`, after 1.0.1 | `c34c73aede45d65d73de74f06fd4e94b242e6c42` | AGPL-3.0 |
| `LW` | Pelican Wings | `main`, after 1.0.0 | `980d54e69e1be92fc42364fb263369086325f7a6` | MIT |

Wings has no 2.x release. Wings 1.13 serves both panel generations. A row that cites `P2` or `W` and does not name a
product or version describes a capability that all of them share.

Evidence is a path at the commit above, written as `prefix:path`. Evidence for Runtime is a test, or the file that shows
the gap.

## Classification

| Status | Meaning |
| --- | --- |
| **Implemented** | Works in Runtime, and the named test covers it |
| **Partial** | Some of it works. The row says what is missing |
| **Planned** | A roadmap entry already covers it |
| **Required** | Needed for full replacement and absent from the roadmap when the audit was made |
| **Excluded** | Deliberately left out, with the reason |

A row becomes implemented only with a test that covers the behaviour. When the panels change, read them again at new
commits and replace the source table in the same change.

## Lifecycle and console

| Capability | Evidence | Status | Runtime |
| --- | --- | --- | --- |
| Start, stop, and restart | `W:server/power.go` | **Implemented** | Recorded operations with a result. `internal/agent/agent_test.go::TestLifecycleOperations`, `internal/control/fleet/rollout_test.go::TestLifecycleCommands` |
| Kill at once | `W:server/power.go` | **Partial** | A stop kills after its grace period. An immediate kill belongs to stop behaviour in [17B](../ROADMAP.md#phase-b-native-execution-parity) |
| Stop by console command or signal | `W:environment/docker/power.go` | **Implemented** | The workload's `stop`, with a time limit. `internal/agent/docker_procedures_test.go::TestDockerSpeaksTheApplicationsLanguage`, `internal/control/sessions/template_test.go` |
| Readiness from console text | `W:server/listeners.go` | **Implemented** | A regular expression with a time limit, besides TCP and HTTP. Same tests |
| Restart after a crash | `W:server/crash.go` | **Implemented** | With a limit within a period, also across agent restarts. A restart of the engine does not count. `internal/agent/docker_native_test.go::TestDockerStopsACrashLoop`, `internal/agent/docker_procedures_test.go::TestDockerDistinguishesAnEngineRestart`, `test/e2e/native_test.go`. See [design choices](#design-choices) |
| Crash record with recent output | `LW:server/crash.go` | **Implemented** | Pelican only. `internal/control/fleet/remains_test.go::TestCrashesAreKeptAndBounded`, `internal/agent/docker_native_test.go::TestDockerReportsMemoryExhaustion` |
| Same state after a machine restart | `W:cmd/root.go` | **Implemented** | `internal/agent/offline_test.go::TestMachineRestartDuringOutageStartsApplications` |
| Start while the control plane is down | None. `W:server/power.go` needs the panel | **Implemented** | Neither panel offers it. Same test |
| Live console and history | `W:router/websocket/websocket.go` | **Implemented** | Docker provider, through the API, CLI, and dashboard. History is searchable and survives restarts and crashes. `internal/control/sessions/sessions_test.go::TestConsoleAcrossServers`, `web/tests/live/sessions.spec.ts`. See [design choices](#design-choices) |
| Send console commands | `W:router/router_server.go` | **Implemented** | A permission of its own. The text is never recorded. `internal/control/sessions/sessions_test.go::TestConsoleAcrossServers` |
| Console output throttling | `W:server/console.go` | **Implemented** | Lines beyond the limit are counted and shown as missing. `internal/agent/session_test.go::TestSessionFloodIsBoundedAndCounted` |
| Log excerpt through the API | `P2:routes/api-client.php` | **Implemented** | Pterodactyl 2.x only. `GET /console/history`, with a search. `internal/control/sessions/sessions_test.go::TestConsoleAcrossServers` |
| Live processor, memory, network, and disk use | `W:environment/docker/stats.go`, `W:server/resources.go` | **Partial** | Measured every 30 seconds, files every five minutes: `internal/agent/usage_test.go`. A live stream is in [17C](../ROADMAP.md#phase-c-operational-management) |
| Bulk power actions | `P2:app/Console/Commands/Server/BulkPowerActionCommand.php` | **Implemented** | Reports a result for each instance. A whole application restarts within its limits. `internal/control/fleet/restart_test.go`, `test/e2e/rollout_test.go` |
| Suspend a server | `P2:routes/api-application.php` | **Required** | Stopping is not a hold, because any operator can start the instance again |
| Prompts for known failures, such as an unaccepted EULA | `LP:app/Extensions/Features` | **Excluded** | Specific to single games. Template variables and readiness messages express the same need |

## Files and SFTP

| Capability | Evidence | Status | Runtime |
| --- | --- | --- | --- |
| Browse, read, and edit files | `W:router/router_server_files.go` | **Implemented** | Docker provider, through the API, CLI, and dashboard. Marks managed, rendered, and drifted files. `internal/control/sessions/sessions_test.go::TestFilesAcrossServers`, `web/tests/live/sessions.spec.ts` |
| Create, rename, copy, delete, and change mode | `W:router/router_server_files.go` | **Implemented** | File and folder copies are staged, leave no links or partial destinations, and respect owner, secret, limit, and drift rules. Modes from `000` to `777` change without following links, and volumes work the same way. `internal/control/sessions/sessions_test.go::TestFileOperationsAcrossServers`, `internal/agent/files/operations_test.go::TestCopyCopiesFilesFoldersAndModes`, `::TestModeChangesPermissionBitsSafely`, `internal/agent/operations_test.go::TestSessionCopiesModesAndSearches`. Rename and delete: `internal/agent/files/files_test.go::TestMoveAndDelete` |
| Upload and download through signed links | `W:router/router_download.go`, `W:router/tokens/upload.go` | **Implemented** | Authenticated requests instead of links. They resume, and folders can be downloaded as archives. `internal/control/transfers/files_test.go::TestUploadSurvivesEveryInterruption`, `internal/control/transfers/files_test.go::TestDownloadSurvivesEveryInterruption` |
| Compress and extract | `W:server/filesystem/compress.go` | **Implemented** | ZIP and gzip-compressed TAR. `internal/agent/files/files_test.go::TestHostileArchivesAreRefusedWhole` |
| Long file actions in the background | `W:router/downloader/downloader.go` | **Implemented** | Wings does this for downloads only, in memory. File jobs survive restarts of the server and the agent, and can be cancelled. `internal/control/sessions/jobs_test.go` |
| Fetch a remote URL into a server | `W:router/downloader/downloader.go` | **Required** | Needs protection against internal addresses |
| List files that no release owns, and import them | None | **Partial** | Neither panel offers it. The agent's search waits for policy bundles. `internal/agent/discovery_test.go`, `internal/control/discovery/discovery_test.go` |
| Search files | `LW:router/router_server_files.go` | **Implemented** | Name, content, kind, size, modified time, and ownership filters over the bounded session channel, with regular expressions. The operator sets a default and a maximum for each limit, and the result names those that were reached. A search never follows links and omits secret-protected content without `secret.reveal`. `internal/agent/files/search_limits_test.go`, `internal/control/sessions/search_test.go`, `internal/agent/files/operations_test.go::TestSearchFiltersAndBounds`, `internal/control/sessions/sessions_test.go::TestFileOperationsAcrossServers` |
| Paths hidden from users | `W:server/filesystem/ignore.go` | **Implemented** | Template data paths and patterns, and protected policies at workspace, group, application, and instance level, protect paths across files, transfers, SFTP, Loop, and discovery. `internal/control/sessions/protected_test.go`, `internal/agent/files/protection_test.go` |
| SFTP with panel identities | `W:sftp/server.go`, `W:sftp/handler.go` | **Implemented** | Runtime accounts, personal SSH keys, permissions, managed-file rules, and auditing through the existing session path. `internal/control/sftp/sftp_test.go::TestSftpGateway`, `internal/control/server/ssh_keys_test.go`. See [sftp.md](sftp.md) |
| SSH keys for SFTP | `P2:routes/api-client.php` | **Implemented** | Personal keys with validation, expiry, and revocation. Same tests |
| Read-only SFTP for a machine | `W:config/config.go` | **Excluded** | Permissions decide who writes. A machine-wide switch would be a second rule |
| Configuration files rewritten at every start | `W:server/config_parser.go`, `W:parser/parser.go` | **Implemented** | Patches and templates for files of a release, and `settings` for files the application owns, including TOML and bounded wildcard paths. Egg changes in formats without semantic patches stay unsupported. `internal/deploy/engine_test.go`, `internal/deploy/adjust_test.go`, `internal/deploy/pattern_test.go`, `internal/control/sessions/template_test.go`, `internal/egg/egg_test.go::TestSemanticFormatsWildcardTargetsAndUnsupportedFiles` |
| Atomic file deployment with rollback | None. `W:server/filesystem/filesystem.go` writes in place | **Implemented** | Neither panel offers it. `internal/agent/agent_test.go::TestFailedReadinessRestoresFilesAndWorkload` |

## Design choices

The two panels share most of this design, because Pelican's daemon began as a copy of Wings. Where they differ, or where
neither fits, these are the choices for the console, files, and hosting:

| Question | Panels | Runtime |
| --- | --- | --- |
| How a browser reaches the console | Both connect the browser to the machine's daemon with a token that lasts ten minutes | **Neither.** Everything passes through the server, because agents accept no connections. Access is checked while a session lasts, so there is no token to renew or steal |
| Console history | Pterodactyl 2.x offers a log excerpt through its API. Pelican keeps recent output with a crash record | **Both ideas, combined.** The agent records output continuously, so one searchable history serves the console, the API, and the time before a crash |
| Output that arrives too quickly | Both drop lines above a limit and say so once, without a count. Only Pterodactyl makes long lines cost more. A slow reader loses the oldest output unannounced in both | **Pterodactyl's limit by amount,** in bytes, with the number of missing lines recorded where they belong. A slow reader loses nothing, because output is sent from the agent's records |
| Command records | Both keep every command in full in the activity log | **Neither.** The log names the person and the time, because a command can contain a password |
| Replacing a file | Pterodactyl truncates it in place. Pelican writes a new one only if the size is unknown | **Pelican's replacement, for every write.** An interrupted upload never leaves half a file |
| Two people editing one file | Neither detects it | A digest of the version that was read, checked when the file is replaced |
| Unpacking an archive | Both write each entry over the live files as they read it and skip special files. Pelican stops at an entry that leaves the folder, after earlier ones were written | **Pelican's refusal, before anything is written.** The archive is checked and unpacked completely first, and refused as a whole. Links are refused too |
| Memory limit | Both add an allowance to the configured limit, 5 to 15 per cent by default, so the application may use more than anybody sees | **Neither.** The limit is exact. Whoever runs a Java application sets its heap below it, and a crash record says when memory was exhausted |
| Limits a machine cannot apply | Both pass them to the engine and ignore its warning that it discarded one | **Neither.** The machine declares what it can enforce, and a release that needs more is placed elsewhere or refused |
| Disk limit | Both count files periodically and stop the server. Pelican can use ext4 and XFS quotas instead | **The counting of both,** for files, volumes, and the container's own layer, because it works on every filesystem. Pelican's quotas are exact and remain possible as a further capability |
| Private registries | Both read the credentials from a file on each machine | **Neither.** They are encrypted in the control plane, belong to a workspace, and travel only with an operation that may pull |
| Unused images | Pterodactyl leaves them. Pelican removes images without a tag when an administrator asks, whoever pulled them | **Pelican's idea, limited to Runtime's own.** Every unused image that the agent pulled is removed after a period, and no other |
| Ports | Both keep a list of allocations for each machine, which an administrator fills in | **Neither.** The agent chooses from a range and checks what the machine uses. An instance keeps its port across releases |
| Crash policy | Both let a server opt out and share one period for each machine, 60 seconds by default, in which a second crash leaves the server stopped. The daemon forgets it on restart | **Their rule, extended.** The release sets how many restarts are allowed in which period, and whether a clean exit counts. The count survives a restart of the agent |
| Crash record | Only Pelican reports a crash to the panel, with its exit code, memory exhaustion, and output. The crash after which it gives up is missing | **Pelican's record, for every crash,** with secret values replaced in the output |
| Data of a deleted server | Both delete it with the server | **Neither.** It is kept and listed until somebody with permission deletes it, which the audit log records |
| Where an installation writes | Both run the script over the server's live files and start the server whatever its exit code was | **Neither.** It fills an empty directory while the application keeps running, and the result is used only as a whole |
| Limits of an installation | Both apply the server's limits or a minimum of the machine, whichever is higher, without a time limit | **Their separate container,** with limits and a time limit that belong to the definition |
| Repeating an installation | Both stop the server and run the script over its files again, so old files remain beside new ones | **Neither.** `reinstall` replaces exactly what the last installation produced and keeps volumes and every other file |
| Changing an installed version | Both need a changed variable and a reinstallation by hand | **Neither.** An installation is identified by its procedure and values, so a deployment with a new version installs it |
| Recognising a start | Both wait for text or an expression in the console, without a limit | **Their text matching,** as one RE2 expression with a time limit, after which the previous release returns |
| Configuration files at start | Both rewrite chosen values and start the server even if that failed | **Their behaviour for files the application owns,** with semantic patches. A failure prevents the start, and a secret is refused |
| Changing a definition | An edited or imported egg applies to every server that uses it at once | **Neither.** Versions are immutable, and an application changes its version in a draft that shows the effect |
| Rules of a variable | Both store validation rules of their web framework, which only the panel can evaluate. Pelican allows several rules as a list | **Typed variables** with a small set of rules, which are checked wherever configuration is published |
| Who sees a variable | Both have a visible and an editable flag for each variable, for every user of the server alike | **Neither.** Permissions at the scope apply, and a secret is a type of its own that nobody reads back |
| Names of supplied variables | Pelican reserves more names than Pterodactyl and renames a colliding variable on import | **Neither.** An imported variable that Runtime supplies itself is left out, and the report says so |
| Format of an egg | Pterodactyl exports JSON. Pelican reads both and exports YAML or JSON | **Pelican's breadth,** for import only |
| Data of a replaced server | Neither can give it to another server | An explicit exchange of volumes, audited, with one writer at all times |
| Finding files | Only Pelican has a search | **Pelican's search, bounded and secret-aware.** Runtime adds regular expressions and limits that the operator sets, names each limit that ended a search, and never exposes rendered content without `secret.reveal` |

## Definitions and installation

| Capability | Evidence | Status | Runtime |
| --- | --- | --- | --- |
| Eggs as reusable definitions | `P2:app/Models/Egg.php` | **Implemented** | Versioned [templates](application-templates.md). `internal/control/templates/templates_test.go::TestApplicationsPinTemplateVersions`, `internal/control/sessions/template_test.go::TestShippedTemplatesInstallAndRun` |
| Egg import and export | `P2:app/Actions/Eggs/Sharing/ImportEgg.php`, `LP:app/Enums/EggFormat.php` | **Partial** | Every export version of both panels can be imported, with a report. `internal/egg/egg_test.go`, `internal/control/templates/templates_test.go::TestImportConvertsAnEgg`, `internal/control/sessions/template_test.go::TestImportedEggInstallsAndRuns`, `web/tests/live/templates.spec.ts`. Nothing is exported as an Egg, because it cannot express volumes, limits, or layers |
| Egg catalogue and updates | `P2:app/Actions/Eggs/Sharing/ImportCatalogEgg.php` | **Excluded** | Requires a central service. Imports come from a file or URL that the operator chooses |
| Typed variables with rules and user access | `P2:app/Services/Servers/VariableValidatorService.php` | **Implemented** | Templates declare types and rules. Permissions at the scope decide who sees and edits a value, not a flag of each variable. `internal/template/template_test.go`, `internal/control/templates/templates_test.go` |
| Encrypted secret variables | None. `P2:app/Models/ServerVariable.php` holds plain values | **Implemented** | Neither panel offers it. `internal/control/secrets/vault_test.go` |
| Startup command and image selection | `P2:routes/api-application.php` | **Implemented** | Workload `command` and `image`. `internal/agent/docker_test.go::TestDockerDeploysAndRollsBack` |
| Allocated port in configuration | `P2:app/Services/Servers/EnvironmentService.php` | **Implemented** | `${runtime.port.<name>}` in templates and environment. `test/e2e/native_test.go` |
| Installation script in its own container | `W:server/install.go` | **Implemented** | Wings ignores the script's exit code. Runtime does not. The procedure's command, numeric user, and CPU limit are validated, kept in template definitions and manifests, and enforced in its own container; existing defaults stay unchanged. `internal/agent/docker_procedures_test.go::TestDockerInstallsAsAWhole`, `::TestDockerProcedureHonoursCommandUserAndCPU`, `internal/agent/procedure_test.go::TestInstallationNeverStartsHalfFinished`, `internal/control/templates/templates_test.go::TestTemplateProceduresKeepCommandUserAndCPU`, `internal/egg/egg_test.go::TestInstallationSettingsAreMappedOrReported` |
| Reinstall | `P2:routes/api-application.php` | **Implemented** | `internal/control/fleet/procedure_test.go::TestProceduresArePlacedAndCarryTheirAccess`, `internal/deploy/install_test.go::TestReplacingAnInstallationSurvivesInterruptionAtEveryStep`, `web/tests/live/templates.spec.ts` |
| Installation log | `W:server/install.go`, `LW:router/router.go` | **Implemented** | Recorded with the operation, without secret values. `internal/agent/procedure_test.go::TestTranscriptKeepsTheEnd` |
| Private image registries | `W:config/config_docker.go` | **Implemented** | `internal/agent/docker_native_test.go::TestDockerPullsFromAPrivateRegistryAndCleansUp`, `internal/control/registries/handler_test.go` |
| Pull the image at every start | `W:environment/docker/container.go` | **Excluded** | The image would change without a release. `internal/agent/docker.go` pulls only what is missing |
| Create a server | `P2:app/Actions/Servers/CreateServer.php` | **Implemented** | A target's replica count creates each instance once. `internal/agent/agent_test.go::TestLostStateIsRediscoveredWithoutDuplicate` |
| Delete a server | `P2:app/Actions/Servers/DeleteServer.php` | **Implemented** | Data is retained and deleted only on request. `internal/agent/offline_test.go::TestRemovalErasesSecretsAndRetainsData`, `internal/control/fleet/remains_test.go::TestDataOfRemovedInstancesIsDeletedOnlyOnRequest` |

## Machines and limits

| Capability | Evidence | Status | Runtime |
| --- | --- | --- | --- |
| Register a machine | `W:cmd/configure.go` | **Implemented** | Single-use enrolment and outbound connections only. `internal/control/fleet/queue_test.go::TestEnrolmentTokensWorkOnce` |
| Group machines by location or tag | `P2:app/Models/Location.php` | **Implemented** | Labels. `internal/control/fleet/rollout_test.go::TestPlacementSpreadsAndRespectsLabelsAndCordons` |
| Choose a machine automatically | `P2:app/Actions/Servers/CreateServer.php` | **Implemented** | Same test |
| Allocate more memory or disk than exists | `P2:app/Models/Node.php` | **Partial** | Placement counts only reservations, so memory and CPU limits may add up to more. Disk space is not reserved. `internal/agent/docker_native_test.go::TestDockerEnforcesLimitsAndKeepsVolumes` |
| Maintenance mode | `P2:app/Models/Node.php` | **Partial** | A cordon stops new placement, tested as above. Draining is in [17B](../ROADMAP.md#phase-b-native-execution-parity) |
| Machine use and versions | `W:router/router_system.go` | **Implemented** | `internal/control/fleet/usage_test.go::TestUsageIsStoredWithSourceTimeAndFreshness`. Agents report their version |
| Diagnostics report | `W:cmd/diagnostics.go` | **Excluded** | Collecting daemon logs remotely can expose secrets. The agent reports structured faults instead |
| Remove unused images | `LW:router/router_system.go` | **Implemented** | Only images that the agent pulled. `internal/agent/docker_native_test.go::TestDockerPullsFromAPrivateRegistryAndCleansUp` |
| Address and port allocations | `P2:app/Models/Allocation.php`, `W:environment/allocations.go` | **Partial** | Fixed and automatic ports without conflicts: `internal/agent/native_test.go::TestConcurrentInstancesGetDifferentPorts`, `internal/control/fleet/remains_test.go::TestNewInstancesAvoidAllocatedPorts`. Addresses are in [17B](../ROADMAP.md#phase-b-native-execution-parity) |
| Memory and processor limits | `W:environment/settings.go` | **Implemented** | `internal/agent/docker_native_test.go::TestDockerEnforcesLimitsAndKeepsVolumes` and `::TestDockerReportsMemoryExhaustion` |
| Disk limit | `W:server/filesystem/disk_space.go`, `LW:server/filesystem/quotas` | **Implemented** | Counted, for the whole instance and for each volume. `internal/agent/native_test.go::TestStorageLimitStopsAnApplication` |
| Swap, input and output weight, and process limits | `W:environment/settings.go` | **Partial** | Swap and processes are enforced: `internal/agent/docker_native_test.go::TestDockerEnforcesLimitsAndKeepsVolumes`. The weight is refused where the kernel lacks it, and its effect has not been tested on one that has it |
| Pin a server to processor threads | `W:environment/settings.go` | **Excluded** | Ties a definition to one machine's hardware. Processor limits cover the need until measurements show otherwise |
| Reduced container privileges | `W:environment/docker/container.go` | **Planned** | [17B](../ROADMAP.md#phase-b-native-execution-parity) isolation. Runtime's containers use engine defaults today |
| Separate networks for servers | None. `W:config/config_docker.go` shares one bridge | **Planned** | [17B](../ROADMAP.md#phase-b-native-execution-parity) private networks |
| Bring in existing data from the machine | Neither. Their daemons expect files in their own directories | **Implemented** | `runtime data import` copies a directory that the machine's administrator allows, in passes while its owner still runs, and verifies it before the instance can start. `internal/agent/importing_test.go::TestDockerRunsOnImportedData`, `internal/control/relocation/import_test.go` |
| Mount host directories | `P2:app/Models/Mount.php`, `W:server/mounts.go` | **Required** | The volumes entry covers storage Runtime owns, not directories the machine's owner shares |
| Move a server to another machine | `P2:app/Actions/Transfers/InitiateTransfer.php`, `W:router/router_transfer.go` | **Planned** | [17B](../ROADMAP.md#phase-b-native-execution-parity) migration |
| Move many servers in one action | `LP:app/Services/Servers/ServerTransferBatchService.php` | **Planned** | Pelican only. Draining in [17B](../ROADMAP.md#phase-b-native-execution-parity) |

## Backups, databases, and schedules

| Capability | Evidence | Status | Runtime |
| --- | --- | --- | --- |
| Create, download, and delete backups | `W:server/backup.go`, `P2:app/Actions/Backups/InitiateBackup.php` | **Planned** | [17C](../ROADMAP.md#phase-c-operational-management) |
| Restore, with optional removal of existing files | `W:server/backup.go` | **Planned** | [17C](../ROADMAP.md#phase-c-operational-management). Wings does not check the archive against its checksum, and has no way back after removing files |
| Count limit that removes the oldest | `P2:app/Actions/Backups/InitiateBackup.php` | **Planned** | Retention in [17C](../ROADMAP.md#phase-c-operational-management) |
| Lock a backup against removal | `P2:routes/api-client.php` | **Required** | Retention without an exception would delete it |
| Ignore patterns | `W:server/backup.go` | **Planned** | Template data paths in [17B](../ROADMAP.md#phase-b-native-execution-parity) |
| S3 storage | `W:server/backup/backup_s3.go`, `P2:config/backups.php` | **Planned** | External storage in [17C](../ROADMAP.md#phase-c-operational-management), under [storage profiles](file-transfers.md#storage-profiles) |
| Several backup hosts | `LP:app/Models/BackupHost.php` | **Planned** | Pelican only. External storage in [17C](../ROADMAP.md#phase-c-operational-management) |
| Create databases and rotate passwords | `P2:app/Actions/Databases/CreateDatabase.php` | **Planned** | Datastore drivers in [17C](../ROADMAP.md#datastores) |
| Database hosts of several kinds | `LP:app/Enums/DatabaseDriver.php` | **Planned** | Datastore drivers in [17C](../ROADMAP.md#datastores) |
| Schedules of power, command, and backup tasks | `P2:app/Jobs/Schedule/RunTaskJob.php` | **Planned** | Workflows in [17C](../ROADMAP.md#workflows). The panels keep no result for each run |
| Schedules in a time zone | `LP:app/Models/Schedule.php` | **Planned** | Pelican only. [17C](../ROADMAP.md#phase-c-operational-management) |
| Share a schedule as a file | `LP:app/Services/Schedules/Sharing` | **Excluded** | Templates and the API can copy schedules |
| Limits on databases, allocations, and backups for each server | `P2:app/Models/Server.php` | **Required** | Delegated access has no quota to stay within |

## People and access

| Capability | Evidence | Status | Runtime |
| --- | --- | --- | --- |
| Accounts, sessions, and passwords | `P2:routes/api-client.php` | **Implemented** | Hashes from a panel can be imported, as [account-access.md](account-access.md#passwords) defines. `internal/control/server/identity_test.go`, `internal/control/server/imported_test.go` |
| Password reset | `P2:app/Notifications/SendPasswordReset.php` | **Implemented** | A reset code from an administrator or the server, without email. `internal/control/server/factor_test.go` |
| Two-factor authentication | `P2:routes/api-client.php` | **Implemented** | Authenticator codes and recovery codes. `internal/control/server/factor_test.go` |
| Passkeys | `LP:app/Livewire/Passkeys.php` | **Implemented** | Pelican only. A second factor, not a replacement for the password. `internal/control/server/factor_test.go` |
| OAuth sign-in | `LP:app/Extensions/OAuth/Schemas` | **Implemented** | Pelican only. OpenID Connect providers. `internal/control/server/sign_in_test.go` |
| CAPTCHA | `LP:app/Extensions/Captcha` | **Excluded** | Depends on an external service. Sign-in limits already apply |
| Subusers with separate permissions | `P2:app/Models/Permission.php`, `LP:app/Enums/SubuserPermission.php` | **Partial** | Grants by scope and environment: `internal/control/server/access_test.go`. A delegated instance is its own application. Quotas for it are in [17C](../ROADMAP.md#phase-c-operational-management) |
| Administrator roles | `LP:app/Enums/RolePermissionModels.php` | **Implemented** | Five built-in roles and custom ones. `internal/control/server/role_test.go`. Pterodactyl has one administrator flag |
| API keys | `P2:app/Models/ApiKey.php` | **Implemented** | Scopes, expiry, and revocation: `internal/control/server/identity_test.go`. Address limits: `internal/control/server/role_test.go` |
| Activity log | `P2:app/Models/ActivityLog.php`, `W:server/activity.go` | **Implemented** | Sealed audit records: `internal/control/server/audit_test.go`. Wings only logs an error when it cannot store an entry |
| Approvals and policies | None | **Implemented** | Neither panel offers it. `internal/control/governance/publication_test.go` |
| Notices to people | `P2:app/Notifications/ServerInstalled.php`, `LP:app/Notifications/BackupCompleted.php` | **Required** | Webhooks reach systems, not people |
| Avatars and server icons | `P2:routes/api-client.php`, `LP:app/Enums/SubuserPermission.php` | **Excluded** | Decoration that adds uploads and storage without helping operation |

## Integration and administration

| Capability | Evidence | Status | Runtime |
| --- | --- | --- | --- |
| API for users and administrators | `P2:routes/api-client.php`, `P2:routes/api-application.php`, `P2:routes/api-admin.php` | **Implemented** | One contract for every client. `internal/control/httpapi/httpapi_test.go` |
| Request limits | `P2:config/http.php`, `P2:app/Enum/ResourceLimit.php` | **Implemented** | Authentication and expensive requests. `internal/control/server/role_test.go` |
| Safe repetition of requests | None. `external_id` is only unique | **Implemented** | Neither panel offers it. `internal/control/fleet/queue_test.go::TestIdempotencyKeyRepeatsTheAnswer` |
| External identifiers for billing systems | `P2:routes/api-application.php` | **Excluded** | Selling hosting is not a goal. Integrations keep Runtime's stable IDs |
| Webhooks | `LP:app/Jobs/ProcessWebhook.php` | **Implemented** | Always signed and retried. Pelican only, where a signature depends on the webhook type. `internal/control/webhooks/webhooks_test.go` |
| Copy of the configuration in Git | None | **Implemented** | One-way commits for each revision over HTTPS or SSH, without secret values, and recovery into an empty workspace. Neither panel offers it. `internal/control/mirrors/mirrors_test.go`, `internal/control/mirrors/recovery_test.go` |
| Live events | `W:events/events.go` | **Implemented** | Resumable events for a workspace. `internal/control/server/history_test.go` |
| Plugins inside the panel | `P2:app/Services/Extensions`, `LP:app/Models/Plugin.php` | **Excluded** | Foreign code inside the control plane could bypass permissions, policies, and auditing. The API, events, webhooks, and MCP server are the extension points |
| Themes | `P2:routes/api-admin.php` | **Excluded** | Presentation for hosting resellers, with a maintenance cost on every interface change |
| Translated interface | `LP:lang/en/activity.php` | **Excluded** | Reconsider when the interface text is stable |
| Health checks | `LP:app/Checks` | **Planned** | Pelican only. [12](../ROADMAP.md#12-telemetry-and-external-automation) |
| Update the panel and daemon | `LW:cmd/selfupdate.go` | **Partial** | Signed releases, restoration after a failure, and agents in batches, as [runtime-updates.md](runtime-updates.md) defines. Not yet run with a published release. The updater and the CLI are updated by hand. `internal/updater/release_test.go`, `internal/updater/compose_test.go` |
| Backup and recovery of the panel itself | None | **Implemented** | Encrypted, incremental backups, and recovery without a running control plane, as [control-recovery.md](control-recovery.md) defines. `internal/control/server/recovery_test.go` |
| Usage telemetry sent to the project | `P2:app/Actions/Telemetry/SendTelemetry.php` | **Excluded** | A self-hosted installation sends nothing about itself. It only reads the list of releases from GitHub |

## Required additions

Each of these needs a roadmap entry before the phase that owns it is designed.

| Addition | Milestone | What it must provide |
| --- | --- | --- |
| Notices to people | 12 | Chosen events by email, separate from webhooks, and without secret values |
| Shared host directories | 17B | An allow list held by the agent, read-only by default, and checked after links are resolved |
| Administrative hold | 17C | Stops an instance and refuses starts, sessions, and schedules until released. Data is kept |
| Quotas for delegated access | 17C | Counts of databases, backups, ports, and schedules, plus total backup size |
| Protected paths | 17C | Implemented; see `instance-sessions.md#protected-paths` and `application-templates.md` |
| Fetching remote files | 17C | Size and time limits, and refusal of internal addresses on every connection and redirect |
| Protected backups | 17C | A lock that retention respects, and that needs permission to remove |

## Reusable code

"Adapt" means copying with changes and notices. "Consult" means writing Runtime's own version with the listed behaviour
and tests as a reference. "Reject" means the design does not fit. Nothing is imported as a module, because most Wings
packages depend on one global configuration, one server type, and the panel's remote API.

| Part | Source | Coupling and quality | Decision |
| --- | --- | --- | --- |
| Paths confined to one directory | `W:server/filesystem/filesystem.go`, `W:server/filesystem/path.go` | Built on Go's `os.Root`, with thorough tests. Tied to the global configuration, quota, and ownership code | **Consult.** `os.Root` is in the standard library. Port the test cases for links and pipes |
| Rename without replacing | `W:server/filesystem/rename_linux.go` | Small and self-contained. Falls back to an ordinary rename without saying so | **Adapt,** and report the fallback |
| Writing a file | `W:server/filesystem/filesystem.go` | Truncates in place. Pelican replaces the file only when the size is unknown | **Reject.** Runtime's staged writes are stronger |
| Disk accounting | `W:server/filesystem/disk_space.go` | Reserves space before writes, but finds the application's own writes only by a periodic walk | **Consult** for uploads. Enforcement needs filesystem quotas |
| Filesystem quotas | `LW:server/filesystem/quotas` | ext4 and XFS only | **Consult** |
| Archives | `W:server/filesystem/archive.go`, `W:server/filesystem/compress.go` | Streams, limits names, and skips devices and hard links. Empty directories are lost, and extraction overwrites in place | **Consult.** Runtime needs its own entry and size limits, and must refuse managed paths |
| Console distribution | `W:system/sink_pool.go` | Small and independent. Drops the oldest output for a slow reader without marking the gap | **Adapt,** and mark lost output |
| Console throttle | `W:server/console.go` | Limits lines in a period, with long lines costing more | **Consult** |
| Console socket | `W:router/websocket/websocket.go` | The browser connects to the machine with a ten-minute token. The activity log keeps each command in full | **Reject.** Agents accept no connections, and commands may contain secrets |
| Statistics | `W:environment/docker/stats.go` | Short, but bound to its environment type | **Consult** for the calculations |
| Installation | `W:server/install.go` | Runs as root, ignores the exit code, has no time limit, and writes environment values to its log | **Reject.** Keep only the idea of a separate container |
| Power and crash detection | `W:server/power.go`, `W:server/crash.go` | Actions are dropped when another is running. Crash history does not survive a daemon restart | **Reject** |
| Configuration rewriting | `W:parser/parser.go` | Covers six formats. Failures are only logged, and the server starts anyway | **Consult** for egg import. Patching stays in `internal/patch` |
| SFTP | `W:sftp/server.go`, `W:sftp/handler.go` | Good limits on handshakes, channels, and open files, on top of `github.com/pkg/sftp`. Permissions are fixed at sign-in, reads are not recorded, and writes go directly to live files | **Consult** for the limits. Write the handlers against Runtime's permissions |
| Remote downloads | `W:router/downloader/downloader.go`, `W:internal/network/address.go` | Checks the address again when connecting and refuses redirects. A cancelled download leaves a partial file, and progress is global | **Adapt** the address checks. Write the transfer as an operation |
| Transfers between machines | `W:server/transfer/source.go`, `W:router/router_transfer.go` | Cannot resume, needs one machine to reach the other, and checks the SHA-256 only after extraction | **Reject** |
| Backups | `W:server/backup.go`, `W:server/backup/backup_s3.go` | SHA-1, no check before restoring, no rollback, and a full local copy before upload | **Reject** |
| Host mount checks | `W:server/mounts.go` | Resolves links and refuses parents that a container can change | **Adapt** |
| Container settings | `W:environment/docker/container.go`, `W:environment/settings.go` | Dropped capabilities, read-only root, no new privileges, and a process limit | **Consult** for the default isolation profile |
| Activity queue | `W:server/activity.go` | Stored in the background, so an action can succeed without a record | **Reject.** Runtime's journal owns this |
| Pterodactyl Panel | `P2:app/Models/Egg.php` | MIT, but PHP bound to Laravel | **Consult** for the egg format only |
| Pelican Panel | `LP:license` | AGPL-3.0 | **Never copy.** Read it for behaviour and formats only |

### Rules for adapted code

- Keep the MIT licence text and its notice, "Copyright (c) 2018 - 2021 Dane Everitt and Contributors", with the source
  and with distributed binaries. State the source repository, path, and commit beside the copied code.
- Check the licence at the exact commit, and that of every dependency the code brings.
- Remove global configuration. Pass limits, clocks, loggers, and identities in explicitly.
- A write to a managed path must use the instance's operation lock and ownership rules. Wings has neither.
- Authorise each action when it happens, not once when a session begins. A revoked grant must stop an open session.
- Record the person, session, and action through Runtime's journal before the effect.
- Keep file contents, commands, and environment values out of errors and logs.
- Bring the relevant upstream tests, and add cases for interruption.