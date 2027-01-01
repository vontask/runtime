import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useRef, useState} from "react";
import type {DragEvent, ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Copy} from "@/ui/copy";
import {Checkbox} from "@/ui/field";
import {Dialog} from "@/ui/dialog";
import {Ledger, Cell} from "@/ui/ledger";
import {Callout, Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {
    extensionPackagesQuery,
    extensionStateQuery,
    packageQuery,
    useExtensionRefresh,
} from "./extension-queries";
import {
    clockTime,
    formatBytes,
    kindLabel,
    permissionText,
    trustLabel,
    describeUse,
} from "./extensions-text";

type InstallStep = "choose" | "review" | "confirm" | "done";

interface InstallState {
    readonly step: InstallStep;
    readonly file: File | undefined;
    readonly inspection: Schema<"ExtensionInspection"> | undefined;
    readonly acknowledged: boolean;
    readonly installed: Schema<"ExtensionPackageVersion"> | undefined;
}

const EMPTY_INSTALL: InstallState = {
    step: "choose", file: undefined, inspection: undefined, acknowledged: false, installed: undefined,
};

interface Removal {
    readonly packageId: string;
    readonly version: string;
    readonly versionUses: readonly Schema<"ExtensionVersionUse">[];
    readonly dependants: readonly Schema<"ExtensionDependant">[];
}

interface RemovalRequest {
    readonly packageId: string;
    readonly version: string;
    readonly uses: readonly Schema<"ExtensionVersionUse">[];
    readonly dependants: readonly Schema<"ExtensionDependant">[];
}

interface InstallInput {
    readonly file: File;
    readonly inspection: Schema<"ExtensionInspection">;
    readonly acknowledged: boolean;
}

function sizeLabel(version: Schema<"ExtensionPackageVersion">): string {
    return `${formatBytes(version.sizeBytes)} · ${String(version.fileCount)} files`;
}

/** Installed packages, the archive picker and drag-and-drop, inspection, and explicit removal. */
export function PackagesPanel(): ReactElement {
    const packages = useQuery(extensionPackagesQuery);
    const state = useQuery(extensionStateQuery);
    const refresh = useExtensionRefresh();
    const client = useQueryClient();
    const announce = useToast();
    const [install, setInstall] = useState<InstallState | undefined>();
    const [removal, setRemoval] = useState<Removal | undefined>();
    const [deleteStorage, setDeleteStorage] = useState(false);

    const inspect = useMutation({
        mutationFn: (file: File) => unwrap(api.POST("/extensions/packages/inspect", {
            params: {query: {confirmUnsigned: true}},
            headers: {"Content-Type": "application/octet-stream"},
            body: file as unknown as string,
            bodySerializer: body => body,
        })),
        onSuccess: inspection => setInstall(previous => previous === undefined ? undefined : ({
            ...previous, step: "review", inspection, acknowledged: false,
        })),
    });

    const installMutation = useMutation({
        mutationFn: (input: InstallInput) =>
            unwrap(api.POST("/extensions/packages", {
                params: {query: {
                    digest: input.inspection.digest,
                    confirmUnsigned: input.inspection.requiresConfirmation ? input.acknowledged : false,
                }},
                headers: {"Content-Type": "application/octet-stream"},
                body: input.file as unknown as string,
                bodySerializer: body => body,
            })),
        onSuccess: async installed => {
            setInstall(previous => previous === undefined ? undefined : ({...previous, step: "done", installed}));
            await refresh();
            announce(`Installed ${installed.packageId} ${installed.version}`);
        },
    });

    const remove = useMutation({
        mutationFn: (input: Removal) => unwrap(api.DELETE("/extensions/packages/{packageId}/versions/{version}", {
            params: {
                path: {packageId: encodeURIComponent(input.packageId), version: input.version},
                query: {deleteStorage},
            },
        })),
        onSuccess: async (_data, input) => {
            setRemoval(undefined);
            await refresh();
            announce(`Removed ${input.packageId} ${input.version}`);
        },
    });

    function openInstall(): void {
        inspect.reset();
        installMutation.reset();
        setInstall(EMPTY_INSTALL);
    }

    function closeInstall(): void {
        setInstall(undefined);
        inspect.reset();
        installMutation.reset();
    }

    function choose(file: File): void {
        inspect.reset();
        installMutation.reset();
        setInstall({step: "choose", file, inspection: undefined, acknowledged: false, installed: undefined});
        inspect.mutate(file);
    }

    async function detailFor(packageId: string): Promise<Schema<"ExtensionPackage"> | undefined> {
        try {
            return await client.fetchQuery(packageQuery(packageId));
        } catch {
            return undefined;
        }
    }

    function patchInstall(patch: Partial<InstallState>): void {
        setInstall(previous => previous === undefined ? undefined : ({...previous, ...patch}));
    }

    async function openRemoval(request: RemovalRequest): Promise<void> {
        const detail: Schema<"ExtensionPackage"> | undefined = await detailFor(request.packageId);
        const latestUses: readonly Schema<"ExtensionVersionUse">[] = detail?.usedBy ?? request.uses;
        const latestDependants: readonly Schema<"ExtensionDependant">[] = detail?.dependants ?? request.dependants;

        remove.reset();
        setDeleteStorage(false);

        setRemoval({
            packageId: request.packageId,
            version: request.version,
            versionUses: latestUses.filter(use => use.version === undefined || use.version === request.version),
            dependants: latestDependants,
        });
    }

    if (packages.data === undefined && packages.error !== null) {
        return <Failure error={packages.error} subject="the installed packages" retry={packages.refetch} />;
    }

    if (packages.data === undefined) {
        return <Pending rows={5} label="Loading packages" />;
    }

    const items: readonly Schema<"ExtensionPackage">[] = packages.data;
    const pendingInspection: boolean = inspect.isPending;

    return (
        <div>
            <Section
                title="Installed packages"
                note={"Each package is installed for the whole installation. Themes and plugins arrive as signed or "
                    + "unsigned .vrpkg archives. Inspect an archive before installing it."}
                actions={<Button tone="primary" icon="asset" onClick={openInstall}>Install package</Button>}
            >
                {items.length === 0 ? (
                    <Empty
                        title="No packages are installed"
                        action={<Button tone="primary" icon="asset" onClick={openInstall}>Install package</Button>}
                    >
                        Install a theme to change how the dashboard looks, or a plugin to add pages and integrations.
                        Runtime behaves as before without any package.
                    </Empty>
                ) : (
                    <div className="mt-8 grid gap-8">
                        {items.map(item => {
                            const latest = item.versions.find(version => version.state === "installed")
                                ?? item.versions[0];

                            const description: string = latest?.manifest?.description ?? "";

                            return (
                                <article key={item.id} aria-label={`${item.id} package`} className="min-w-0">
                                    <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                                        <h3 className="text-lead font-semibold">{latest?.manifest?.name ?? item.name}</h3>
                                        <span className="font-mono text-code text-ink-mute">{item.id}</span>
                                        <span className="rounded-xs bg-sunk px-1.5 py-0.5 text-tiny font-medium text-ink-soft">
                                            {kindLabel(item.kind)}
                                        </span>
                                    </div>
                                    {description !== "" && <p className="mt-0.5 max-w-2xl text-ink-soft">{description}</p>}
                                    <div className="mt-3 overflow-x-auto">
                                        <Ledger
                                            label={`Versions of ${item.id}`}
                                            columns={[
                                                "Version", "State", "Signer and trust", "Compatibility", "Used by", "",
                                            ]}
                                        >
                                            {item.versions.map(version => {
                                                const allUses: readonly Schema<"ExtensionVersionUse">[] =
                                                    item.usedBy ?? [];

                                                const uses: readonly Schema<"ExtensionVersionUse">[] = allUses
                                                    .filter(use => use.version === version.version);

                                                const keyId: string | undefined = version.signature.keyId;

                                                const runtimeText: string =
                                                    `Runtime ${version.manifest?.runtime ?? "range unknown"}`;

                                                return (
                                                    <tr key={version.versionId}>
                                                        <Cell>
                                                            <span className="font-mono text-code">{version.version}</span>
                                                            <span className="mt-0.5 block text-note text-ink-mute">
                                                                {sizeLabel(version)}
                                                            </span>
                                                        </Cell>
                                                        <Cell label="State">
                                                            {version.state === "installed" ? "Installed" : "Removed"}
                                                            <span className="mt-0.5 block text-note text-ink-mute">{clockTime(version.createdAt)}</span>
                                                        </Cell>
                                                        <Cell label="Signer and trust">
                                                            {trustLabel(version.signature)}
                                                            {version.signature.signed && keyId !== undefined && (
                                                                <span className="mt-0.5 block font-mono text-note text-ink-mute">
                                                                    {keyId.slice(0, 12)}
                                                                </span>
                                                            )}
                                                        </Cell>
                                                        <Cell label="Compatibility">
                                                            {version.compatibility === undefined
                                                                ? version.manifest?.runtime ?? "Unknown"
                                                                : version.compatibility.compatible
                                                                    ? "Compatible with this server"
                                                                    : "Not compatible with this server"}
                                                            <span className="mt-0.5 block text-note text-ink-mute">
                                                                {runtimeText}
                                                            </span>
                                                        </Cell>
                                                        <Cell label="Used by">
                                                            {uses.length === 0 ? <span className="text-ink-mute">Not in use</span> : (
                                                                <ul className="grid gap-1">
                                                                    {uses.map((use, index) => (
                                                                        <li key={`${use.kind}-${String(use.id ?? index)}`} className="text-note">
                                                                            {describeUse(use)}
                                                                        </li>
                                                                    ))}
                                                                </ul>
                                                            )}
                                                        </Cell>
                                                        <Cell>
                                                            {version.state === "installed" && (
                                                                <Button
                                                                    small
                                                                    tone="quiet"
                                                                    aria-label={`Remove ${item.id} ${version.version}`}
                                                                    onClick={() => void openRemoval({
                                                                        packageId: item.id,
                                                                        version: version.version,
                                                                        uses,
                                                                        dependants: item.dependants,
                                                                    })}
                                                                >
                                                                    Remove
                                                                </Button>
                                                            )}
                                                        </Cell>
                                                    </tr>
                                                );
                                            })}
                                        </Ledger>
                                    </div>
                                </article>
                            );
                        })}
                    </div>
                )}
            </Section>

            <Dialog
                open={install !== undefined}
                wide
                title={installTitle(install?.step)}
                summary={installSummary(install?.step, install?.inspection)}
                onClose={closeInstall}
            >
                {install !== undefined && (
                    <InstallDialog
                        state={install}
                        busy={pendingInspection || installMutation.isPending}
                        error={inspect.error ?? installMutation.error}
                        signaturesRequired={state.data?.signaturesRequired === true}
                        onChoose={choose}
                        onBack={() => {
                            installMutation.reset();
                            setInstall(EMPTY_INSTALL);
                        }}
                        onContinue={() => patchInstall({step: "confirm"})}
                        onReview={() => patchInstall({step: "review"})}
                        onAcknowledge={acked => patchInstall({acknowledged: acked})}
                        onInstall={() => {
                            if (install.file !== undefined && install.inspection !== undefined) {
                                installMutation.mutate({
                                    file: install.file,
                                    inspection: install.inspection,
                                    acknowledged: install.acknowledged,
                                });
                            }
                        }}
                        onClose={closeInstall}
                    />
                )}
            </Dialog>

            <Dialog
                open={removal !== undefined}
                title={removal === undefined ? "Remove package" : `Remove ${removal.packageId} ${removal.version}?`}
                summary={"Removal keeps a tombstone so the same version can never be installed again with other "
                    + "contents."}
                onClose={() => {
                    setRemoval(undefined);
                    remove.reset();
                }}
            >
                {removal !== undefined && (
                    <div className="flex min-h-0 flex-col">
                        <div className="grid gap-4 overflow-y-auto px-5 pt-1 pb-5">
                            {removal.versionUses.length > 0 && (
                                <Callout tone="warning">
                                    <p className="font-medium">This version is still in use</p>
                                    <ul className="mt-1.5 grid gap-1">
                                        {removal.versionUses.map((use, index) => (
                                            <li key={`${use.kind}-${String(use.id ?? index)}`}>{describeUse(use)}</li>
                                        ))}
                                    </ul>
                                    <p className="mt-2">
                                        Deactivate or replace these uses first. Removing this version is refused while
                                        they exist.
                                    </p>
                                </Callout>
                            )}
                            {removal.dependants.length > 0 && (
                                <Callout tone="warning">
                                    <p className="font-medium">Other installed packages depend on this package</p>
                                    <ul className="mt-1.5 grid gap-1">
                                        {removal.dependants.map(dependant => (
                                            <li key={dependant.versionId} className="font-mono text-code">
                                                {`${dependant.packageId} ${dependant.version} needs ${dependant.range}`}
                                            </li>
                                        ))}
                                    </ul>
                                    <p className="mt-2">
                                        The server refuses the removal if it would break one of these packages.
                                    </p>
                                </Callout>
                            )}
                            <p className="text-ink-soft">
                                The archive is deleted and the version stops being served. Audit records about it are
                                kept. Activations, if any still exist, remain in place.
                            </p>
                            <Checkbox
                                label="Also delete stored plugin data for removed activations"
                                note={"Storage of any activation that still exists is always kept. "
                                    + "This cannot be undone."}
                                checked={deleteStorage}
                                onChange={setDeleteStorage}
                            />
                            <Refusal error={remove.error} />
                        </div>
                        <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                            <Button
                                tone="quiet"
                                onClick={() => {
                                    setRemoval(undefined);
                                    remove.reset();
                                }}
                            >
                                Cancel
                            </Button>
                            <Button
                                tone="danger"
                                busy={remove.isPending}
                                disabled={removal.versionUses.length > 0}
                                onClick={() => remove.mutate(removal)}
                            >
                                Remove version
                            </Button>
                        </footer>
                    </div>
                )}
            </Dialog>
        </div>
    );
}

function installTitle(step: InstallStep | undefined): string {
    switch (step) {
        case "choose":
            return "Install a package";
        case "review":
            return "Review the package";
        case "confirm":
            return "Confirm installation";
        case "done":
            return "Package installed";
        default:
            return "Install a package";
    }
}

function installSummary(
    step: InstallStep | undefined,
    inspection: Schema<"ExtensionInspection"> | undefined,
): string | undefined {
    switch (step) {
        case "choose":
            return "Choose a .vrpkg archive or drop it here. Runtime inspects it before anything is installed.";
        case "review":
            return inspection === undefined
                ? undefined
                : `${inspection.manifest.name} ${inspection.manifest.version}`
                    + ` by ${inspection.manifest.publisher.name}`;
        case "confirm":
            return "Nothing is installed until you confirm. The archive is installed with the digest shown.";
        case "done":
            return "The package is installed for this installation.";
        default:
            return undefined;
    }
}

interface InstallDialogProps {
    readonly state: InstallState;
    readonly busy: boolean;
    readonly error: unknown;
    readonly signaturesRequired: boolean;
    readonly onChoose: (file: File) => void;
    readonly onBack: () => void;
    readonly onContinue: () => void;
    readonly onReview: () => void;
    readonly onAcknowledge: (acknowledged: boolean) => void;
    readonly onInstall: () => void;
    readonly onClose: () => void;
}

function InstallDialog(props: InstallDialogProps): ReactElement {
    const {
        state, busy, error, signaturesRequired, onChoose, onBack, onContinue, onReview, onAcknowledge, onInstall,
        onClose,
    } = props;

    const chooser = useRef<HTMLInputElement>(null);
    const [hovering, setHovering] = useState(false);

    function drop(event: DragEvent<HTMLDivElement>): void {
        event.preventDefault();
        setHovering(false);

        const file: File | undefined = event.dataTransfer.files[0];

        if (file !== undefined) {
            onChoose(file);
        }
    }

    if (state.step === "choose") {
        return (
            <div className="flex min-h-0 flex-col">
                <div className="grid gap-4 overflow-y-auto px-5 pt-1 pb-5">
                    <div
                        onDragOver={event => {
                            event.preventDefault();
                            setHovering(true);
                        }}
                        onDragLeave={() => setHovering(false)}
                        onDrop={drop}
                        className={`grid justify-items-center gap-3 rounded-md px-4 py-8 text-center transition-colors inset-ring ${
                            hovering ? "bg-here-wash inset-ring-2 inset-ring-here" : "bg-sunk inset-ring-rule"
                        }`}
                    >
                        <p className="font-medium">Drop a package archive here</p>
                        <p className="max-w-sm text-note text-ink-mute">
                            One ZIP archive with manifest.json at its root, at most 32 MiB. Or choose the file from this
                            computer.
                        </p>
                        <Button icon="asset" busy={busy} onClick={() => chooser.current?.click()}>
                            Choose package archive
                        </Button>
                        <input
                            ref={chooser}
                            type="file"
                            hidden
                            accept=".vrpkg,application/zip,application/octet-stream"
                            aria-label="Choose a package archive"
                            onChange={event => {
                                const file: File | undefined = event.target.files?.[0];

                                event.target.value = "";

                                if (file !== undefined) {
                                    onChoose(file);
                                }
                            }}
                        />
                    </div>
                    {busy && <p role="status" className="text-note text-ink-soft">Inspecting the archive…</p>}
                    <Refusal error={error} />
                </div>
                <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                    <Button tone="quiet" onClick={onClose}>Cancel</Button>
                </footer>
            </div>
        );
    }

    if (state.step === "done") {
        const installed: Schema<"ExtensionPackageVersion"> | undefined = state.installed;

        const installedText: string = installed === undefined
            ? "The package is installed."
            : `${installed.manifest?.name ?? installed.packageId} ${installed.version} is installed and ready to use.`;

        return (
            <div className="flex min-h-0 flex-col">
                <div className="grid gap-3 overflow-y-auto px-5 pt-1 pb-5">
                    <p className="text-ink-soft">{installedText}</p>
                    {installed?.kind === "theme" && (
                        <p className="text-ink-soft">
                            Open the Themes tab to preview and activate it.
                        </p>
                    )}
                    {installed?.kind === "plugin" && (
                        <p className="text-ink-soft">
                            Activate the plugin in a workspace before its pages and widgets appear.
                        </p>
                    )}
                </div>
                <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                    <Button tone="primary" onClick={onClose}>Done</Button>
                </footer>
            </div>
        );
    }

    const inspection: Schema<"ExtensionInspection"> | undefined = state.inspection;

    if (inspection === undefined) {
        return <div className="px-5 pb-5"><Refusal error={error} /></div>;
    }

    if (state.step === "review") {
        return (
            <div className="flex min-h-0 flex-col">
                <div className="grid gap-5 overflow-y-auto px-5 pt-1 pb-5">
                    <PackageInspection inspection={inspection} />
                    {!inspection.installable && (
                        <Callout tone="warning">
                            <p className="font-medium">This package cannot be installed</p>
                            <p className="mt-0.5">Resolve every problem listed above before trying again.</p>
                        </Callout>
                    )}
                    <Refusal error={error} />
                </div>
                <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                    <Button tone="quiet" onClick={onBack}>Choose another</Button>
                    <Button
                        tone="primary"
                        disabled={!inspection.installable || inspection.alreadyInstalled}
                        onClick={onContinue}
                    >
                        Continue to confirmation
                    </Button>
                </footer>
            </div>
        );
    }

    const confirmText: string = inspection.manifest.kind === "theme"
        ? "Installing adds this theme to the gallery. It does not activate it."
        : "Installing adds this plugin to the installation. Each workspace chooses separately whether to activate it.";

    const ackNote: string = signaturesRequired
        ? "This installation requires signatures, so an unsigned package is refused."
        : "Unsigned or untrusted packages can be changed by anyone who can replace the archive. "
            + "Install it only if you trust where it came from.";

    return (
        <div className="flex min-h-0 flex-col">
            <div className="grid gap-5 overflow-y-auto px-5 pt-1 pb-5">
                <div className="grid gap-1 rounded-sm bg-sunk p-3">
                    <p className="font-medium">{`${inspection.manifest.name} ${inspection.manifest.version}`}</p>
                    <p className="font-mono text-code text-ink-mute">{inspection.manifest.id}</p>
                    <p className="mt-1 break-all font-mono text-code text-ink-soft">{inspection.digest}</p>
                </div>
                <p className="text-ink-soft">{confirmText}</p>
                {inspection.requiresConfirmation && (
                    <Checkbox
                        label={inspection.signature.signed
                            ? "I understand this package is signed by a publisher key this installation does not trust"
                            : "I understand this package is unsigned"}
                        note={ackNote}
                        checked={state.acknowledged}
                        onChange={onAcknowledge}
                    />
                )}
                <Refusal error={error} />
            </div>
            <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                <Button tone="quiet" disabled={busy} onClick={onReview}>
                    Back to inspection
                </Button>
                <Button
                    tone="primary"
                    busy={busy}
                    disabled={inspection.requiresConfirmation && !state.acknowledged}
                    onClick={onInstall}
                >
                    Install package
                </Button>
            </footer>
        </div>
    );
}

function PackageInspection({inspection}: {readonly inspection: Schema<"ExtensionInspection">}): ReactElement {
    const {manifest, signature, compatibility, requests, resolution, blockers} = inspection;

    const sizeText: string = `${formatBytes(inspection.sizeBytes)} compressed, `
        + `${formatBytes(inspection.expandedBytes)} expanded, ${String(inspection.fileCount)} files`;

    const keyText: string = signature.keyId?.slice(0, 16) ?? "unknown";

    const signatureText: string = signature.signed
        ? signature.trusted
            ? `Signed by ${manifest.publisher.name} with a key this installation trusts `
                + `(${signature.algorithm ?? "Ed25519"}, key ${keyText}).`
            : `Signed with an Ed25519 key (${keyText}) that this installation does not trust for `
                + `${manifest.publisher.name}.`
        : "This archive is unsigned. Nothing proves who built it.";

    const buildNote: string = compatibility.development
        ? " (a development build, so the runtime range was not checked)"
        : `, version ${compatibility.serverVersion}`;

    const compatibilityText: string = compatibility.compatible
        ? `Compatible with this server${buildNote}. The package asks for Runtime `
            + `${compatibility.runtimeRange}.`
        : `Not compatible with this server${buildNote}`
            + `. The package asks for Runtime ${compatibility.runtimeRange}.`;

    const noRequests: boolean = requests.permissions.length === 0 && requests.outboundHosts.length === 0
        && requests.events.length === 0 && requests.schedules.length === 0 && requests.storageBytes === 0;

    const scheduleText: string = requests.schedules
        .map(schedule => `${schedule.name} (${schedule.cron} ${schedule.timeZone})`)
        .join(", ");

    const memoryText: string = `up to ${formatBytes(requests.memoryBytes ?? 0)}, with a `
        + `${String(requests.deadlineSeconds ?? 10)} s call deadline`;

    return (
        <div className="grid gap-5">
            <section aria-label="Package identity" className="grid gap-1.5">
                <h3 className="font-semibold">What this package is</h3>
                <p className="text-ink-soft">{manifest.description}</p>
                <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1 text-note">
                    <dt className="text-ink-mute">Identity</dt>
                    <dd className="font-mono text-code break-all">{`${manifest.id} ${manifest.version}`}</dd>
                    <dt className="text-ink-mute">Kind</dt>
                    <dd>{kindLabel(manifest.kind)}</dd>
                    <dt className="text-ink-mute">Publisher</dt>
                    <dd>{manifest.publisher.name}</dd>
                    {manifest.license !== undefined && (
                        <>
                            <dt className="text-ink-mute">License</dt>
                            <dd>{manifest.license}</dd>
                        </>
                    )}
                    <dt className="text-ink-mute">Size</dt>
                    <dd>{sizeText}</dd>
                </dl>
            </section>

            <section aria-label="Digest and signature" className="grid gap-1.5">
                <h3 className="font-semibold">Digest and signature</h3>
                <div className="flex flex-wrap items-center gap-2 text-note">
                    <span className="text-ink-mute">SHA-256</span>
                    <code className="break-all font-mono text-code text-ink">{inspection.digest}</code>
                    <Copy value={inspection.digest} label="Copy package digest" />
                </div>
                <p className="text-note text-ink-soft">{signatureText}</p>
            </section>

            <section aria-label="Compatibility" className="grid gap-1.5">
                <h3 className="font-semibold">Compatibility</h3>
                <p className="text-note text-ink-soft">{compatibilityText}</p>
                {compatibility.warnings.map(warning => (
                    <p key={warning} className="text-note text-warn">{warning}</p>
                ))}
            </section>

            <section aria-label="Requested permissions" className="grid gap-2">
                <h3 className="font-semibold">What it asks for</h3>
                {manifest.kind === "theme" ? (
                    <p className="text-note text-ink-soft">
                        A theme requests no permissions. It supplies colour tokens, optional CSS with local images and
                        fonts only, and styles the dashboard without running scripts.
                    </p>
                ) : noRequests ? (
                    <p className="text-note text-ink-soft">
                        This plugin requests no access, hosts, events, schedules or storage.
                    </p>
                ) : (
                    <div className="grid gap-3">
                        {requests.permissions.length > 0 && (
                            <div>
                                <p className="text-note font-medium text-ink-mute">Runtime permissions</p>
                                <ul className="mt-1 grid gap-1.5">
                                    {requests.permissions.map(permission => {
                                        const text = permissionText(permission);

                                        return (
                                            <li key={permission} className={`flex flex-wrap gap-x-2 text-note ${text.sensitive ? "text-warn" : "text-ink-soft"}`}>
                                                <span className={`font-medium ${text.sensitive ? "text-warn" : "text-ink"}`}>
                                                    {text.label}
                                                </span>
                                                <span>{text.description}</span>
                                                <code className="font-mono text-tiny text-ink-mute">{permission}</code>
                                                {text.sensitive && <span className="font-medium">Sensitive</span>}
                                            </li>
                                        );
                                    })}
                                </ul>
                            </div>
                        )}
                        {requests.outboundHosts.length > 0 && (
                            <div>
                                <p className="text-note font-medium text-ink-mute">Outbound network hosts</p>
                                <ul className="mt-1 flex flex-wrap gap-1.5">
                                    {requests.outboundHosts.map(host => (
                                        <li key={host} className="rounded-xs bg-warn-wash px-1.5 py-0.5 font-mono text-tiny text-warn">
                                            {host}
                                        </li>
                                    ))}
                                </ul>
                            </div>
                        )}
                        {requests.events.length > 0 && (
                            <p className="text-note text-ink-soft">
                                <span className="font-medium text-ink">Events: </span>
                                {requests.events.join(", ")}
                            </p>
                        )}
                        {requests.schedules.length > 0 && (
                            <p className="text-note text-ink-soft">
                                <span className="font-medium text-ink">Schedules: </span>
                                {scheduleText}
                            </p>
                        )}
                        {requests.storageBytes > 0 && (
                            <p className="text-note text-ink-soft">
                                <span className="font-medium text-ink">Storage: </span>
                                {`up to ${formatBytes(requests.storageBytes)} per activation`}
                            </p>
                        )}
                        {requests.memoryBytes !== undefined && requests.memoryBytes > 0 && (
                            <p className="text-note text-ink-soft">
                                <span className="font-medium text-ink">Backend memory: </span>
                                {memoryText}
                            </p>
                        )}
                    </div>
                )}
            </section>

            <section aria-label="Dependencies and problems" className="grid gap-1.5">
                <h3 className="font-semibold">Dependencies and problems</h3>
                {manifest.dependencies !== undefined && Object.keys(manifest.dependencies).length > 0 && (
                    <p className="text-note text-ink-soft">
                        <span className="font-medium text-ink">Declared dependencies: </span>
                        {Object.entries(manifest.dependencies).map(([id, range]) => `${id} ${range}`).join(", ")}
                    </p>
                )}
                {resolution.packages.length > 0 && (
                    <p className="text-note text-ink-soft">
                        <span className="font-medium text-ink">Resolved: </span>
                        {resolution.packages.map(item => `${item.id} ${item.version}`).join(", ")}
                    </p>
                )}
                {resolution.message !== undefined && (
                    <p className="text-note text-fail">{resolution.message}</p>
                )}
                {blockers.length === 0 ? (
                    <p className="text-note text-ink-soft">
                        No problems were found. {inspection.alreadyInstalled
                            ? "This exact version is already installed."
                            : inspection.requiresConfirmation
                                ? "Installation needs your explicit acknowledgement of the signature status."
                                : "The signature and digest are ready for installation."}
                    </p>
                ) : (
                    <ul className="grid gap-1.5">
                        {blockers.map(blocker => (
                            <li key={`${blocker.code}-${blocker.message}`} className="rounded-sm bg-fail-wash px-2.5 py-2 text-note text-fail">
                                <span className="font-medium">{blocker.message}</span>
                                {blocker.uses !== undefined && blocker.uses.length > 0 && (
                                    <ul className="mt-1 list-disc pl-4">
                                        {blocker.uses.map((use, index) => (
                                            <li key={`${use.kind}-${String(use.id ?? index)}`}>{describeUse(use)}</li>
                                        ))}
                                    </ul>
                                )}
                                {blocker.dependants !== undefined && blocker.dependants.length > 0 && (
                                    <ul className="mt-1 list-disc pl-4">
                                        {blocker.dependants.map(dependant => (
                                            <li key={dependant.versionId}>
                                                {`${dependant.packageId} ${dependant.version} needs `
                                                    + `${dependant.range}`}
                                            </li>
                                        ))}
                                    </ul>
                                )}
                            </li>
                        ))}
                    </ul>
                )}
            </section>
        </div>
    );
}
