import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Copy} from "@/ui/copy";

import {describeUse, formatBytes, kindLabel, permissionText} from "./extensions-text";

export function PackageInspection({inspection}: {readonly inspection: Schema<"ExtensionInspection">}): ReactElement {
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
                        A theme requests no permissions. It changes colours and styles, and runs no scripts.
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
