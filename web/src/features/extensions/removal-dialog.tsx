import {useMutation} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {useExtensionRefresh} from "./extension-queries";
import {describeUse} from "./extensions-text";

export interface Removal {
    readonly packageId: string;
    readonly version: string;
    readonly uses: readonly Schema<"ExtensionVersionUse">[];
    readonly dependants: readonly Schema<"ExtensionDependant">[];
}

interface DialogProps {
    readonly removal: Removal;
    readonly onClose: () => void;
}

/** Confirms the removal of one version, naming what still uses it. */
export function RemovalDialog({removal, onClose}: DialogProps): ReactElement {
    const refresh = useExtensionRefresh();
    const announce = useToast();
    const [deleteStorage, setDeleteStorage] = useState(false);
    const {packageId, version, uses, dependants} = removal;

    const remove = useMutation({
        mutationFn: () => unwrap(api.DELETE("/extensions/packages/{packageId}/versions/{version}", {
            params: {path: {packageId: encodeURIComponent(packageId), version}, query: {deleteStorage}},
        })),
        onSuccess: async () => {
            onClose();

            await refresh();
            announce(`Removed ${packageId} ${version}`);
        },
    });

    return (
        <Dialog open title={`Remove ${packageId} ${version}?`} onClose={onClose}>
            <Form
                action="Remove version"
                tone="danger"
                busy={remove.isPending}
                blocked={uses.length > 0}
                error={remove.error}
                onSubmit={() => remove.mutate()}
                onCancel={onClose}
            >
                {uses.length > 0 && (
                    <Callout tone="warning">
                        <p className="font-medium">This version is still in use</p>
                        <ul className="mt-1.5 grid gap-1">
                            {uses.map((use, index) => (
                                <li key={`${use.kind}-${String(use.id ?? index)}`}>{describeUse(use)}</li>
                            ))}
                        </ul>
                        <p className="mt-2">Deactivate or replace these first.</p>
                    </Callout>
                )}
                {dependants.length > 0 && (
                    <Callout tone="warning">
                        <p className="font-medium">Other installed packages depend on this package</p>
                        <ul className="mt-1.5 grid gap-1">
                            {dependants.map(dependant => (
                                <li key={dependant.versionId}>
                                    {`${dependant.packageId} ${dependant.version} needs ${dependant.range}`}
                                </li>
                            ))}
                        </ul>
                        <p className="mt-2">The server refuses the removal if it would break one of them.</p>
                    </Callout>
                )}
                <p>
                    The package file is deleted and this version number can never be installed again. Existing plugin
                    activations and audit records are kept.
                </p>
                <Checkbox
                    label="Also delete stored plugin data for removed activations"
                    note="Data of activations that still exist is kept. This cannot be undone."
                    checked={deleteStorage}
                    onChange={setDeleteStorage}
                />
            </Form>
        </Dialog>
    );
}
