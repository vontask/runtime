import {useRef, useState} from "react";
import type {DragEvent, ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Checkbox} from "@/ui/field";
import {Callout, Refusal} from "@/ui/notice";

import {PackageInspection} from "./package-inspection";

export type InstallStep = "choose" | "review" | "confirm" | "done";

export interface InstallState {
    readonly step: InstallStep;
    readonly file: File | undefined;
    readonly inspection: Schema<"ExtensionInspection"> | undefined;
    readonly acknowledged: boolean;
    readonly installed: Schema<"ExtensionPackageVersion"> | undefined;
}

export function installTitle(step: InstallStep | undefined): string {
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

export function installSummary(
    step: InstallStep | undefined,
    inspection: Schema<"ExtensionInspection"> | undefined,
): string | undefined {
    switch (step) {
        case "choose":
            return "Runtime checks the package before anything is installed.";
        case "review":
            return inspection === undefined
                ? undefined
                : `${inspection.manifest.name} ${inspection.manifest.version}`
                    + ` by ${inspection.manifest.publisher.name}`;
        case "confirm":
            return "Nothing is installed until you confirm.";
        case "done":
            return undefined;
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

export function InstallSteps(props: InstallDialogProps): ReactElement {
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
                            Preview and activate it under Themes.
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
                    Back to review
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
