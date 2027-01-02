import {useMutation, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {Dialog} from "@/ui/dialog";
import {useToast} from "@/ui/toast";

import {extensionStateQuery, useExtensionRefresh} from "./extension-queries";
import {installSummary, installTitle, InstallSteps, type InstallState} from "./install-steps";

const EMPTY_INSTALL: InstallState = {
    step: "choose", file: undefined, inspection: undefined, acknowledged: false, installed: undefined,
};

interface InstallInput {
    readonly file: File;
    readonly inspection: Schema<"ExtensionInspection">;
    readonly acknowledged: boolean;
}

/** Chooses a package, inspects it, and installs exactly what was inspected. */
export function InstallDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const state = useQuery(extensionStateQuery);
    const refresh = useExtensionRefresh();
    const announce = useToast();
    const [install, setInstall] = useState<InstallState>(EMPTY_INSTALL);

    function patch(change: Partial<InstallState>): void {
        setInstall(previous => ({...previous, ...change}));
    }

    const inspect = useMutation({
        mutationFn: (file: File) => unwrap(api.POST("/extensions/packages/inspect", {
            params: {query: {confirmUnsigned: true}},
            headers: {"Content-Type": "application/octet-stream"},
            body: file as unknown as string,
            bodySerializer: body => body,
        })),
        onSuccess: inspection => patch({step: "review", inspection, acknowledged: false}),
    });

    const installation = useMutation({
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
            patch({step: "done", installed});
            await refresh();
            announce(`Installed ${installed.packageId} ${installed.version}`);
        },
    });

    function choose(file: File): void {
        inspect.reset();
        installation.reset();
        setInstall({...EMPTY_INSTALL, file});
        inspect.mutate(file);
    }

    return (
        <Dialog
            open
            wide
            title={installTitle(install.step)}
            summary={installSummary(install.step, install.inspection)}
            onClose={onClose}
        >
            <InstallSteps
                state={install}
                busy={inspect.isPending || installation.isPending}
                error={inspect.error ?? installation.error}
                signaturesRequired={state.data?.signaturesRequired === true}
                onChoose={choose}
                onBack={() => {
                    installation.reset();
                    setInstall(EMPTY_INSTALL);
                }}
                onContinue={() => patch({step: "confirm"})}
                onReview={() => patch({step: "review"})}
                onAcknowledge={acknowledged => patch({acknowledged})}
                onInstall={() => {
                    if (install.file !== undefined && install.inspection !== undefined) {
                        installation.mutate({
                            file: install.file,
                            inspection: install.inspection,
                            acknowledged: install.acknowledged,
                        });
                    }
                }}
                onClose={onClose}
            />
        </Dialog>
    );
}
