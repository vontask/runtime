import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {discoveredTextQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {countNoun} from "@/features/groups/group-text";
import {FindingList} from "@/features/loop/finding-list";
import {Button} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Dialog} from "@/ui/dialog";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";

import {explainAdoption, explainFile, type FileAction, type FoundFile} from "./file-text";

interface DialogProps {
    readonly file: FoundFile;
    readonly readable: boolean;
    readonly actions: readonly FileAction[];
    readonly onAct: (action: FileAction) => void;
    readonly onClose: () => void;
}

/** Shows what is known about a discovered file, with its text where a search collected it. */
export function PreviewDialog({file, readable, actions, onAct, onClose}: DialogProps): ReactElement {
    const {slug} = useWorkspace();
    const {path, size, instanceId, instanceName, instances, modifiedAt, firstAt, latestAt, expiresAt} = file;
    const {applicationId, environmentId, withheld} = file;
    const reason: string | undefined = explainFile(file);
    const adoption: string | undefined = explainAdoption(file);

    return (
        <Dialog
            open
            wide
            title={path.slice(path.lastIndexOf("/") + 1)}
            summary={<span className="font-mono text-code break-all">{path}</span>}
            onClose={onClose}
        >
            <div className="grid min-h-0 grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                <dl className="grid gap-x-6 gap-y-1.5 border-y border-rule py-3 sm:grid-cols-[8rem_minmax(0,1fr)]">
                    <dt className="text-ink-mute">Found on</dt>
                    <dd>
                        <Link
                            to="/$workspace/instances/$instanceId"
                            params={{workspace: slug, instanceId}}
                            className="underline decoration-edge underline-offset-3"
                        >
                            {instanceName}
                        </Link>
                        {instances > 1 && ` and ${countNoun(instances - 1, "other instance")} with the same content`}
                    </dd>
                    <dt className="text-ink-mute">Size</dt>
                    <dd>{formatBytes(size)}</dd>
                    <dt className="text-ink-mute">Changed</dt>
                    <dd><Moment at={modifiedAt} /></dd>
                    <dt className="text-ink-mute">Discovered</dt>
                    <dd><Moment at={firstAt} />, last seen <Moment at={latestAt} /></dd>
                </dl>
                {adoption !== undefined && <Callout>{adoption}</Callout>}
                {reason !== undefined && reason !== adoption && <Callout>{reason}</Callout>}
                {withheld === "credentials" && (
                    <div className="text-ink-soft">
                        <p className="mb-3">Detection judges by names, formats, and random text, so it can be wrong.</p>
                        <FindingList
                            findings={[{kind: "file", confidence: "likely"}]}
                            file={{applicationId, environmentId, path}}
                        />
                    </div>
                )}
                {reason === undefined && !readable && (
                    <Callout>
                        Reading the text needs access to the files of this instance and to its configuration.
                    </Callout>
                )}
                {readable && <FileContent file={file} />}
                {readable && expiresAt !== undefined && (
                    <p className="text-note text-ink-mute">
                        The collected text is deleted <Moment at={expiresAt} />. The activity log records who read it.
                    </p>
                )}
            </div>
            {actions.length > 0 && (
                <footer className="flex flex-wrap justify-end gap-2 border-t border-rule px-5 py-3">
                    {actions.includes("dismiss") && (
                        <Button tone="quiet" onClick={() => onAct("dismiss")}>Dismiss</Button>
                    )}
                    {actions.includes("return") && (
                        <Button onClick={() => onAct("return")}>Return to undecided</Button>
                    )}
                    {actions.includes("import") && (
                        <Button tone="primary" onClick={() => onAct("import")}>Import</Button>
                    )}
                </footer>
            )}
        </Dialog>
    );
}

function FileContent({file}: {readonly file: FoundFile}): ReactElement {
    const {id} = useWorkspace();
    const {data, error, isPending, refetch} = useQuery(discoveredTextQuery(id, file.id));

    return (
        <>
            {error !== null && <Failure error={error} subject="the text of this file" retry={refetch} />}
            {isPending && <Pending rows={4} />}
            {data !== undefined && (
                <>
                    {data.findings.length > 0 && (
                        <section aria-label="Credentials in this file">
                            <p className="mb-3 max-w-2xl text-ink-soft">
                                {countNoun(data.findings.length, "credential")} stayed on the machine, and the text
                                below shows a reference in place of each. Detection can be wrong, and it can miss
                                credentials, so read the text before you import it.
                            </p>
                            <FindingList findings={data.findings} file={file} />
                        </section>
                    )}
                    <CodeView exact label={`Content of ${file.path}`} path={file.path} value={data.content} />
                </>
            )}
        </>
    );
}
