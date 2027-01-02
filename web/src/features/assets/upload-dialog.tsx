import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useEffect, useRef, useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {useToast} from "@/ui/toast";

import {checkName, suggestName, uploadAsset, type Progress} from "./asset-upload";

interface DialogProps {
    /** Uploads another version of this asset instead of asking for a name and a scope. */
    readonly asset?: Schema<"Asset">;
    readonly scopeId?: string;
    readonly onDone?: (version: Schema<"AssetVersion">) => void;
    readonly onClose: () => void;
}

function describeUpload(name: string, {version, verification, examination}: Schema<"AssetVersion">): string {
    const uploaded = `${name} v${version} uploaded`;

    if (verification === "declared") {
        return `${uploaded}. It can be published once the server has verified it.`;
    }

    if (examination === "held") {
        return `${uploaded}. It seems to hold credentials, which somebody has to allow before it can be published.`;
    }

    return examination === "pending"
        ? `${uploaded}. It can be published once the server has checked it for credentials.`
        : uploaded;
}

export function UploadDialog({asset, scopeId, onDone, onClose}: DialogProps): ReactElement {
    const {id, name: root, tree, can} = useWorkspace();
    const initial: string = asset?.scopeId ?? scopeId ?? tree.root?.scope.id ?? "";
    const [file, setChosenFile] = useState<File>();
    const [name, setAssetName] = useState(asset?.name ?? "");
    const [label, setVersionLabel] = useState("");
    const [place, setScopeId] = useState(can("config.write", {scopeId: initial}) ? initial : "");
    const [progress, setUploadProgress] = useState<Progress>();
    const controller = useRef<AbortController>(undefined);
    const client = useQueryClient();
    const announce = useToast();

    useEffect(() => () => controller.current?.abort(), []);

    const scopes = [...tree.nodes.values()].filter(node => can("config.write", {scopeId: node.scope.id}));
    const mistake: string | undefined = name === "" ? undefined : checkName(name);

    const mutation = useMutation({
        mutationFn: (source: File) => {
            const current = new AbortController();

            controller.current = current;

            return uploadAsset(
                id,
                source,
                {scopeId: place, name, label: label.trim()},
                setUploadProgress,
                current.signal,
            );
        },
        onSuccess: async version => {
            await client.invalidateQueries({queryKey: [id, "asset"]});

            announce(describeUpload(name, version));

            onDone?.(version);
            onClose();
        },
        onSettled: () => setUploadProgress(undefined),
    });

    function choose(next: File | undefined): void {
        setChosenFile(next);

        if (next !== undefined && name === "") {
            setAssetName(suggestName(next.name));
        }
    }

    const busy: boolean = mutation.isPending;

    return (
        <Dialog
            open
            title={asset === undefined ? "Upload asset" : `New version of ${asset.name}`}
            summary="Nothing that runs changes until a version is added to a draft and published."
            onClose={onClose}
        >
            <Form
                action="Upload"
                busy={busy}
                blocked={file === undefined || file.size === 0 || checkName(name) !== undefined || place === ""}
                error={mutation.error}
                onSubmit={() => file !== undefined && mutation.mutate(file)}
                onCancel={onClose}
                {...(busy ? {dismissal: "Stop"} : {})}
            >
                <Field
                    label="File"
                    hint={file === undefined ? undefined : formatBytes(file.size)}
                    error={file?.size === 0 ? "This file is empty." : undefined}
                >
                    {links => (
                        <Input
                            {...links}
                            type="file"
                            className="py-1.5"
                            disabled={busy}
                            onChange={event => choose(event.target.files?.[0])}
                        />
                    )}
                </Field>
                {asset === undefined && (
                    <>
                        <Field label="Name" hint="Uploading to a name in use adds a version to it." error={mistake}>
                            {links => (
                                <Input
                                    {...links}
                                    code
                                    maxLength={100}
                                    disabled={busy}
                                    value={name}
                                    onChange={event => setAssetName(event.target.value)}
                                />
                            )}
                        </Field>
                        <Field label="Belongs to" hint="People who can read configuration there can use it.">
                            {links => (
                                <Select
                                    {...links}
                                    disabled={busy}
                                    value={place}
                                    onChange={event => setScopeId(event.target.value)}
                                >
                                    <option value="" disabled>Choose a scope</option>
                                    {scopes.map(node => (
                                        <option key={node.scope.id} value={node.scope.id}>
                                            {describePath(node, root)}
                                        </option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                    </>
                )}
                <Field label="Label" hint="Optional, such as the version its author gave it.">
                    {links => (
                        <Input
                            {...links}
                            maxLength={100}
                            disabled={busy}
                            value={label}
                            onChange={event => setVersionLabel(event.target.value)}
                        />
                    )}
                </Field>
                {progress !== undefined && <UploadProgress progress={progress} />}
            </Form>
        </Dialog>
    );
}

const STAGES: Readonly<Record<Progress["stage"], string>> = {
    reading: "Reading the file",
    sending: "Uploading",
    finishing: "Finishing",
};

function UploadProgress({progress}: {readonly progress: Progress}): ReactElement {
    const {stage, done, total} = progress;
    const share: number = Math.floor(done / total * 100);
    const title: string = STAGES[stage];

    return (
        <div>
            <p className="flex justify-between gap-3">
                <span>{title}</span>
                <span className="text-ink-soft">{formatBytes(done)} of {formatBytes(total)}</span>
            </p>
            <div
                role="progressbar"
                aria-label={title}
                aria-valuenow={share}
                aria-valuemin={0}
                aria-valuemax={100}
                className="mt-1.5 h-1.5 bg-sunk"
            >
                <div className="h-full bg-action" style={{width: `${share}%`}} />
            </div>
            <p className="mt-1.5 text-note text-ink-mute">
                If this stops, choose the same file again within a day to continue.
            </p>
        </div>
    );
}
