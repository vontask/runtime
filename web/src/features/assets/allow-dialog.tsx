import {useMutation, useQueryClient} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {EXPOSURE_PERMISSION} from "@/features/secrets/conversion-access";
import {explainKind, locateFinding, type Finding} from "@/features/secrets/credential-findings";
import {Dialog, Form} from "@/ui/dialog";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

interface AllowProps {
    readonly asset: Schema<"Asset">;
    readonly version: Schema<"AssetVersion">;
    readonly onClose: () => void;
}

/** Lists the credentials in a version and lets it be published with them. */
export function AllowDialog({asset, version, onClose}: AllowProps): ReactElement {
    const {id, can} = useWorkspace();
    const {name, scopeId} = asset;
    const client = useQueryClient();
    const announce = useToast();
    const allows: boolean = can(EXPOSURE_PERMISSION, {scopeId}) && can("config.write", {scopeId});
    const findings: readonly Finding[] = (version.findings ?? []).filter(({confidence}) => confidence !== "possible");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/workspaces/{workspaceId}/assets/{assetId}/versions/{version}/credentials", {
            params: {path: {workspaceId: id, assetId: asset.id, version: version.version}},
            // Exactly what is listed here, so that nothing unseen is allowed.
            body: {findings: findings.map(finding => ({id: finding.id, action: "allow" as const}))},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "asset"]});

            announce(`${name} v${version.version} can be published`);

            onClose();
        },
    });

    return (
        <Dialog
            open
            title={`Credentials in ${name} v${version.version}`}
            summary="This version cannot be published until somebody allows what was found in it."
            onClose={onClose}
        >
            <Form
                action={findings.length === 1 ? "Allow it" : "Allow all of them"}
                tone="danger"
                busy={mutation.isPending}
                blocked={!allows}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
                dismissal="Back"
            >
                <ul className="border-t border-edge">
                    {findings.map(finding => (
                        <li key={finding.id} className="border-b border-rule py-2.5">
                            <p className="font-mono text-code font-semibold break-all">{finding.path}</p>
                            <p className="break-words text-ink-soft">{locateFinding(finding)}</p>
                            <p className="text-ink-mute">{explainKind(finding.kind)}</p>
                        </li>
                    ))}
                </ul>
                {version.partial === true && (
                    <p className="text-ink-soft">Part of the file could not be examined, so it may hold others.</p>
                )}
                <Callout tone="warning">
                    {allows
                        ? "Everyone who can read this asset can then read what was found. To keep it secret, remove it "
                            + "from the file and upload the file again."
                        : "Remove what was found from the file and upload the file again, or ask a workspace "
                            + "administrator to allow it."}
                </Callout>
            </Form>
        </Dialog>
    );
}
