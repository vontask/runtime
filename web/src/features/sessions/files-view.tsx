import {useQueryClient} from "@tanstack/react-query";
import {useBlocker, useNavigate, useSearch} from "@tanstack/react-router";
import {useEffect, useRef, useState, useSyncExternalStore} from "react";
import type {ReactElement, RefObject} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {useWorkspace, type Environment} from "@/app/workspace";
import {nameOwnedItem} from "@/features/configuration/item-pane";
import {FileGuard} from "@/features/files/file-guard";
import {createKeep, KeepContext, type FileKeep} from "@/features/files/file-keep";
import {Dialog, Form} from "@/ui/dialog";
import {Choice, Select} from "@/ui/field";

import {DownloadList, useDownloads} from "./file-download";
import {splitPath} from "./file-path";
import {createQueue, isActive, type UploadQueue} from "./file-upload";
import {InstanceConfiguration} from "./instance-configuration";
import {JobList} from "./job-list";
import {LiveBrowser} from "./live-browser";
import {CONFIGURATION} from "./managed-notice";
import {useTerms, type SessionAccess, type SessionProvider} from "./session-access";
import {UploadList} from "./upload-list";

type Side = "live" | "configuration";

interface ChoiceProps {
    readonly side: Side;
    /** The side that was shown last, which outlives this choice. */
    readonly shownRef: RefObject<Side | undefined>;
    readonly onChange: (side: Side) => void;
}

/** Switches sides. Each side draws its own copy, so the new one takes over the focus of the one that was used. */
function SideChoice({side, shownRef, onChange}: ChoiceProps): ReactElement {
    const container = useRef<HTMLSpanElement>(null);

    useEffect(() => {
        if (shownRef.current !== undefined && shownRef.current !== side) {
            container.current?.querySelector<HTMLElement>("input:checked")?.focus({preventScroll: true});
        }

        shownRef.current = side;
    }, [shownRef, side]);

    return (
        <span ref={container} className="inline-flex">
            <Choice<Side>
                label="Files to show"
                value={side}
                options={[{value: "live", label: "Live files"}, {value: "configuration", label: "Configuration"}]}
                onChange={onChange}
            />
        </span>
    );
}

interface ViewProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly provider: SessionProvider | undefined;
}

/**
 * The files of one instance: those on its machine, and those that its configuration puts there. Both share the open
 * path, the open folders, and the place in the text, and each keeps its own unsaved text while the other is shown.
 */
export function FilesView({instance, access, provider}: ViewProps): ReactElement {
    const {id, can, findScope, findEnvironment} = useWorkspace();
    const {volume, show} = useSearch({strict: false});
    const {applicationId: scopeId, environmentId} = instance;
    const {workload} = useTerms(instance);
    const client = useQueryClient();
    const navigate = useNavigate();
    const downloads = useDownloads(instance.id);
    const offered: boolean = provider?.capabilities.has("volumes.files") === true;
    const volumes: readonly string[] = offered ? (workload?.volumes ?? []).map(({name}) => name) : [];
    const node: ScopeNode | undefined = findScope(scopeId);
    const environment: Environment | undefined = findEnvironment(environmentId);
    const [keep] = useState<FileKeep>(createKeep);

    const [queue] = useState<UploadQueue>(() => createQueue(id, instance.id, () => {
        void client.invalidateQueries({queryKey: ["live", id, instance.id, "listing"]});
    }));

    const uploads = useSyncExternalStore(queue.watch, queue.read);
    const active: boolean = uploads.some(isActive);

    useEffect(() => queue.stop, [queue]);

    // Moving between folders keeps the uploads. Leaving the files stops them.
    const blocker = useBlocker({
        shouldBlockFn: ({current, next}) => active && current.pathname !== next.pathname,
        enableBeforeUnload: () => active,
        withResolver: true,
    });

    const source = node === undefined || environment === undefined || !can("config.read", {scopeId, environmentId})
        ? undefined
        : {node, environment};

    const shownRef = useRef<Side>(undefined);
    const side: Side = show === CONFIGURATION && source !== undefined ? "configuration" : "live";

    /** Shows the other side at the same path, or at another one that was asked for. */
    function change(next: Side, path?: string): void {
        const {folder, name} = splitPath(path ?? "");

        void navigate({
            to: ".",
            search: previous => ({
                ...previous,
                show: next === "live" ? undefined : CONFIGURATION,
                item: undefined,
                volume: undefined,
                // A volume has no counterpart in the configuration, so its path leads nowhere there.
                ...(previous.volume === undefined ? {} : {path: undefined, file: undefined}),
                ...(path === undefined ? {} : {path: folder === "" ? undefined : folder, file: name}),
            }),
        });
    }

    function describe(owner: string): string {
        const [kind, where = "", path = ""] = owner.split("\n");

        if (kind !== "live") {
            return `${nameOwnedItem(owner)} in the configuration`;
        }

        return where === "" ? `${path} on ${instance.name}` : `${path} in the volume ${where}`;
    }

    const places: readonly (string | undefined)[] = [...new Set([undefined, ...volumes, volume])];

    const lead: ReactElement = (
        <>
            {source !== undefined && (
                <SideChoice key={side} side={side} shownRef={shownRef} onChange={next => change(next)} />
            )}
            {side === "live" && places.length > 1 && (
                <Select
                    aria-label="Directory"
                    className="w-auto! max-w-48 max-md:order-1 [&>select]:h-7"
                    value={volume ?? ""}
                    onChange={event => {
                        const chosen: string = event.target.value;

                        void navigate({
                            to: ".",
                            search: previous => ({
                                ...previous,
                                volume: chosen === "" ? undefined : chosen,
                                path: undefined,
                                file: undefined,
                            }),
                        });
                    }}
                >
                    {places.map(item => (
                        <option key={item ?? ""} value={item ?? ""}>
                            {item === undefined ? "Live directory" : `Volume ${item}`}
                        </option>
                    ))}
                </Select>
            )}
        </>
    );

    return (
        <KeepContext value={keep}>
            <UploadList instance={instance} access={access} items={uploads} queue={queue} />
            <JobList instanceId={instance.id} access={access} />
            <DownloadList instanceId={instance.id} downloads={downloads} />
            {side === "configuration" && source !== undefined
                ? (
                    <InstanceConfiguration
                        {...source}
                        instance={instance}
                        lead={lead}
                        onLive={path => change("live", path)}
                    />
                )
                : (
                    <LiveBrowser
                        key={volume ?? ""}
                        instance={instance}
                        access={access}
                        lead={lead}
                        queue={queue}
                        download={downloads.start}
                        onConfigure={source === undefined ? undefined : path => change("configuration", path)}
                    />
                )}
            <FileGuard keep={keep} describe={describe} />
            {blocker.status === "blocked" && (
                <Dialog open title="Leave while files are uploading?" onClose={blocker.reset}>
                    <Form
                        action="Leave"
                        tone="danger"
                        busy={false}
                        error={null}
                        onSubmit={blocker.proceed}
                        onCancel={blocker.reset}
                        dismissal="Stay"
                    >
                        <p>
                            Uploads that have not finished stop. To continue one from where it stopped, choose the same
                            file again.
                        </p>
                    </Form>
                </Dialog>
            )}
        </KeepContext>
    );
}
