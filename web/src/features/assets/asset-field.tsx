import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {assetsQuery, assetVersionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Button} from "@/ui/button";
import {Digest} from "@/ui/copy";
import {Checkbox, Field, Select} from "@/ui/field";
import {Failure} from "@/ui/notice";
import {Status} from "@/ui/status";

import {describeState, isUsable} from "./asset-state";
import {UploadDialog} from "./upload-dialog";

type Reference = Schema<"AssetReference">;

export function describeVersion(item: Schema<"AssetVersion">): string {
    const {version, label, size} = item;
    const state: string | undefined = describeState(item);

    return `v${version}${label === undefined ? "" : ` (${label})`}, ${formatBytes(size)}`
        + (state === undefined ? "" : `, ${state}`);
}

interface FieldProps {
    readonly value: Reference | undefined;
    /** Where an upload started from here goes. */
    readonly scopeId: string;
    readonly onChange: (value: Reference) => void;
}

/** Chooses one exact version, so a later upload changes nothing by itself. */
export function AssetField({value, scopeId, onChange}: FieldProps): ReactElement {
    const {id, can, findScope} = useWorkspace();
    const assets = useQuery(assetsQuery(id));
    const versions = useQuery({...assetVersionsQuery(id, value?.id ?? ""), enabled: value !== undefined});
    const [uploading, setUploadOpen] = useState(false);
    const executable: boolean = value?.executable ?? false;
    const listed: boolean = assets.data?.some(asset => asset.id === value?.id) ?? false;
    const known: boolean = versions.data?.some(item => item.version === value?.version) ?? false;

    if (assets.error !== null) {
        return <Failure error={assets.error} subject="assets" retry={assets.refetch} />;
    }

    function chooseAsset(assetId: string): void {
        const asset: Schema<"Asset"> | undefined = assets.data?.find(item => item.id === assetId);

        if (asset !== undefined) {
            // Without a version the server chooses the newest one that can be used.
            onChange({
                id: asset.id,
                executable,
                ...(isUsable(asset.latest) ? {version: asset.latest.version} : {}),
            });
        }
    }

    return (
        <div className="grid max-w-2xl gap-4">
            <Field label="Asset">
                {links => (
                    <Select {...links} value={value?.id ?? ""} onChange={event => chooseAsset(event.target.value)}>
                        <option value="" disabled>
                            {assets.data?.length === 0 ? "No assets yet" : "Choose an asset"}
                        </option>
                        {value !== undefined && !listed && (
                            <option value={value.id}>{value.name ?? "Current asset"}</option>
                        )}
                        {assets.data?.map(asset => (
                            <option key={asset.id} value={asset.id}>
                                {asset.name} ({findScope(asset.scopeId)?.scope.name ?? "another scope"})
                            </option>
                        ))}
                    </Select>
                )}
            </Field>
            {value !== undefined && (
                <Field label="Version" hint="It stays on this version until someone changes it here.">
                    {links => (
                        <Select
                            {...links}
                            value={value.version ?? ""}
                            onChange={event => onChange({
                                id: value.id,
                                version: Number(event.target.value),
                                executable,
                            })}
                        >
                            {value.version === undefined && <option value="" disabled>Newest usable version</option>}
                            {!known && value.version !== undefined && (
                                <option value={value.version}>v{value.version}</option>
                            )}
                            {versions.data?.map(item => (
                                <option key={item.version} value={item.version} disabled={!isUsable(item)}>
                                    {describeVersion(item)}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
            )}
            {value !== undefined && (
                <Checkbox
                    label="Executable"
                    checked={executable}
                    onChange={next => onChange({...value, executable: next})}
                />
            )}
            {can("config.write", {scopeId}) && (
                <Button className="justify-self-start" icon="add" onClick={() => setUploadOpen(true)}>
                    Upload an asset
                </Button>
            )}
            {uploading && (
                <UploadDialog
                    scopeId={scopeId}
                    onDone={({assetId, version}) => onChange({id: assetId, version, executable})}
                    onClose={() => setUploadOpen(false)}
                />
            )}
        </div>
    );
}

export function AssetSummary({reference}: {readonly reference: Reference}): ReactElement {
    const {name, version, size, digest, executable, verification} = reference;

    return (
        <div>
            <p>
                Asset <strong className="font-semibold">{name ?? "without a visible name"}</strong>
                {version !== undefined && <>, version {version}</>}
                {size !== undefined && <>, {formatBytes(size)}</>}
                {executable === true && <>, executable</>}
            </p>
            {verification === "declared" && (
                <p><Status tone="moving">Being verified, which publication waits for</Status></p>
            )}
            {verification === "failed" && <p><Status tone="failed">Failed verification</Status></p>}
            {digest !== undefined && <Digest value={digest} />}
        </div>
    );
}
