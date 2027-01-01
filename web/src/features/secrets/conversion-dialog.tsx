import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, ApiError, isCode, unwrap, type Schema} from "@/api/client";
import {conversionQuery, referencesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Choice} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Callout, Failure, Pending} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import type {Conversion} from "./conversion-access";

type Preview = Schema<"ConversionPreview">;
type Item = Schema<"ConversionItem">;
type Destination = "revision" | "draft";
type Place = Pick<Schema<"ConversionCreate">, "draftId" | "confirmation">;

function countVariables(count: number): string {
    return count === 1 ? "1 variable" : `${count} variables`;
}

/** Names the variables, secret versions, and configuration that a preview shows. */
function identifyPreview({baseRevision, items}: Preview): string {
    const parts: readonly string[] = items.map(({entryId, secret}) =>
        `${entryId}/${secret?.id ?? ""}/${secret?.version ?? ""}`);

    return [baseRevision, ...parts.toSorted()].join();
}

interface ConversionProps extends Conversion {
    readonly onDone?: () => void;
    readonly onClose: () => void;
}

/** Shows what a conversion affects, takes the decision, and then says what still holds a protected value. */
export function ConversionDialog({target, entries, onDone, onClose}: ConversionProps): ReactElement {
    const {id, can} = useWorkspace();
    const {draft, select} = useDraft();
    const [destination, setDestination] = useState<Destination>(can("config.publish") ? "revision" : "draft");
    const [governed, setGoverned] = useState(false);
    const client = useQueryClient();
    const announce = useToast();
    const exposes: boolean = target === "plaintext";
    const draftId: string | undefined = destination === "draft" ? draft?.id : undefined;
    const request = {to: target, entryIds: [...entries]};
    const plan = useQuery(conversionQuery(id, {...request, ...(draftId === undefined ? {} : {draftId})}));
    const preview: Preview | undefined = plan.data;

    /** Opens a draft for the conversion. Its confirmation counts only if it covers what the reader has seen. */
    async function openDraft(shown: Preview): Promise<Place> {
        const created: Schema<"Draft"> = await unwrap(api.POST("/workspaces/{workspaceId}/drafts", {
            params: {path: {workspaceId: id}},
            body: {title: exposes ? "Turn secrets into plaintext" : "Turn variables into secrets"},
        }));

        select(created.id);

        const renewed: Preview = await unwrap(api.POST("/workspaces/{workspaceId}/variables/conversions/preview", {
            params: {path: {workspaceId: id}},
            body: {...request, draftId: created.id},
        }));

        if (identifyPreview(shown) !== identifyPreview(renewed)) {
            throw new ApiError("confirmation_stale", "The configuration has changed.", 409);
        }

        return {
            draftId: created.id,
            ...(renewed.confirmation === undefined ? {} : {confirmation: renewed.confirmation}),
        };
    }

    const mutation = useMutation({
        mutationFn: async (shown: Preview) => {
            const {confirmation} = shown;

            const place: Place = destination === "draft" && draftId === undefined
                ? await openDraft(shown)
                : {
                    ...(draftId === undefined ? {} : {draftId}),
                    ...(confirmation === undefined ? {} : {confirmation}),
                };

            return unwrap(api.POST("/workspaces/{workspaceId}/variables/conversions", {
                params: {path: {workspaceId: id}},
                body: {...request, ...place},
            }));
        },
        onSuccess: ({draftId: held, revision}) => {
            onDone?.();

            if (held !== undefined) {
                announce(`${countVariables(entries.length)} added to your draft`);

                onClose();
            } else if (exposes) {
                announce(`Published as revision ${revision?.number ?? ""}`);

                onClose();
            }
        },
        onError: error => {
            if (isCode(error, "approval_required")) {
                setGoverned(true);

                setDestination("draft");
            } else {
                // A used or outdated confirmation cannot be repeated, so the reader decides again on what is true now.
                void plan.refetch();
            }
        },
        onSettled: () => client.invalidateQueries({
            queryKey: [id],
            predicate: ({queryKey}) => ["draft", "revision", "secret"].includes(String(queryKey[1])),
        }),
    });

    const {data: result, error} = mutation;

    if (result?.revision !== undefined && !exposes) {
        return <ProtectionResult result={result} revision={result.revision.number} onClose={onClose} />;
    }

    const blocked: boolean = preview === undefined
        || preview.items.some(({blockers}) => blockers.length > 0)
        || preview.violations.some(({introduced}) => introduced);

    const outdated: boolean = isCode(error, "confirmation_required", "confirmation_stale");
    const verb: string = exposes ? "Expose" : "Protect";

    return (
        <Dialog
            open
            title={exposes ? "Turn into plaintext" : entries.length === 1 ? "Turn into a secret" : "Turn into secrets"}
            summary={exposes
                ? "Each value is written into the configuration instead of staying in a secret."
                : "Each value moves into an encrypted secret that its variable refers to."}
            onClose={onClose}
        >
            <Form
                action={destination === "draft" ? "Add to draft" : `${verb} ${countVariables(entries.length)}`}
                tone={exposes ? "danger" : "primary"}
                busy={mutation.isPending || plan.isFetching}
                blocked={blocked}
                error={outdated || isCode(error, "approval_required") ? null : error}
                onSubmit={() => preview !== undefined && mutation.mutate(preview)}
                onCancel={onClose}
            >
                {plan.error !== null && <Failure error={plan.error} subject="this conversion" retry={plan.refetch} />}
                {preview === undefined && plan.error === null && <Pending rows={2} />}
                {outdated && (
                    <Callout tone="warning">
                        Something changed after this list was loaded. It is up to date again, so check it before you
                        continue.
                    </Callout>
                )}
                {preview !== undefined && <PreviewList preview={preview} />}
                {exposes && !blocked && (
                    <Callout tone="warning">
                        <p className="font-semibold">
                            Everyone who can read this configuration will see{" "}
                            {entries.length === 1 ? "the value" : "these values"}
                        </p>
                        <p>
                            The plaintext also stays in the history permanently, even if you turn it into a secret again
                            later.
                        </p>
                    </Callout>
                )}
                {can("config.publish") && !governed && (
                    <Choice
                        label="When it takes effect"
                        value={destination}
                        options={[
                            {value: "revision", label: "Publish now"},
                            {value: "draft", label: draft === undefined ? "Add to a new draft" : "Add to my draft"},
                        ]}
                        onChange={setDestination}
                    />
                )}
                {governed && (
                    <Callout>
                        A policy asks for approval here. Add the conversion to your draft and submit that for review.
                    </Callout>
                )}
                {destination === "draft" && exposes && (
                    <p className="text-note text-ink-mute">
                        The draft names the secret version without its value, which is read only when the draft is
                        published.
                    </p>
                )}
            </Form>
        </Dialog>
    );
}

function PreviewList({preview}: {readonly preview: Preview}): ReactElement {
    return (
        <>
            <ul className="border-t border-edge">
                {preview.items.map(item => <PreviewRow key={item.entryId} item={item} />)}
            </ul>
            {preview.violations.filter(({introduced}) => introduced).map(({code, path, message}) => (
                <Callout key={`${code}/${path ?? ""}/${message}`} tone="warning">{message}</Callout>
            ))}
        </>
    );
}

const SHOWN_PATHS = 5;

/** The answer lists at most 100 uses, so more applications may exist than it names. */
function describeUse({applications, applicationCount}: Item): string {
    const paths: readonly string[] = [...new Set(applications.map(({applicationPath}) => applicationPath))];

    if (paths.length === 0) {
        return "No application uses this definition";
    }

    const hidden: number = paths.length - SHOWN_PATHS;
    const names: string = paths.slice(0, SHOWN_PATHS).join(", ");

    if (applicationCount > applications.length) {
        return `Used by ${names}, and many more`;
    }

    return hidden > 0 ? `Used by ${names}, and ${hidden} more` : `Used by ${names}`;
}

function PreviewRow({item}: {readonly item: Item}): ReactElement {
    const {secret, blockers} = item;

    return (
        <VariableRow variable={item}>
            {secret !== undefined && (
                <p className="text-ink-soft">
                    From the secret {secret.name ?? "without a visible name"}
                    {secret.version === undefined ? "" : `, version ${secret.version}`}
                </p>
            )}
            <p className="break-words text-ink-soft">{describeUse(item)}</p>
            {blockers.map(({code, message}) => (
                <p key={code} className="mt-1 flex gap-2 text-warn">
                    <Icon name="warning" className="mt-[3px]" />{message}
                </p>
            ))}
        </VariableRow>
    );
}

interface VariableProps {
    readonly variable: Pick<Item, "name" | "scopeId" | "environmentId">;
    readonly children: ReactNode;
}

function VariableRow({variable, children}: VariableProps): ReactElement {
    const {findEnvironment} = useWorkspace();
    const {name, scopeId, environmentId} = variable;

    return (
        <li className="border-b border-rule py-2.5">
            <p className="flex flex-wrap items-baseline justify-between gap-x-4">
                <span className="font-mono text-code font-semibold break-all">{name}</span>
                <span>
                    <ScopeLink scopeId={scopeId} />
                    <span className="text-ink-mute">, {findEnvironment(environmentId)?.name ?? "all environments"}</span>
                </span>
            </p>
            {children}
        </li>
    );
}

function describeHistory({revisionCount, draftCount, releaseCount}: Schema<"ConversionHistory">): string {
    const places: readonly string[] = ([
        [revisionCount, "revision"],
        [draftCount, "draft"],
        [releaseCount, "release"],
    ] as const).filter(([count]) => count > 0).map(([count, noun]) => `${count} ${noun}${count === 1 ? "" : "s"}`);

    return new Intl.ListFormat("en-AU").format(places);
}

interface ResultProps {
    readonly result: Schema<"Conversion">;
    readonly revision: number;
    readonly onClose: () => void;
}

/** Protecting a value does not remove its copies, so the reader learns where they are and what helps. */
function ProtectionResult({result, revision, onClose}: ResultProps): ReactElement {
    const {items} = result;
    const single: boolean = items.length === 1;

    const kept: boolean = items.some(({history}) => history !== undefined && describeHistory(history) !== "");

    return (
        <Dialog
            open
            title={`${countVariables(items.length)} protected`}
            summary={`Revision ${revision} is published. Applications receive the same ${single ? "value" : "values"}.`}
            onClose={onClose}
        >
            <div className="grid grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                {kept && (
                    <Callout tone="warning">
                        <p className="font-semibold">Older copies are still readable</p>
                        <p>
                            Published revisions and releases cannot be changed, so they keep the plaintext. If a value
                            is a credential, have it reissued and save the new one as the next version of the secret.
                        </p>
                    </Callout>
                )}
                <ul className="border-t border-edge">
                    {items.map(item => {
                        const {entryId, secret, history} = item;
                        const places: string = history === undefined ? "" : describeHistory(history);

                        return (
                            <VariableRow key={entryId} variable={item}>
                                <p className="text-ink-soft">
                                    Now in the secret {secret?.name ?? "without a visible name"}
                                </p>
                                {places !== "" && <p className="text-ink-soft">Still in plaintext in {places}</p>}
                            </VariableRow>
                        );
                    })}
                </ul>
            </div>
            <footer className="flex justify-end border-t border-rule px-5 py-3">
                <Button tone="primary" onClick={onClose}>Done</Button>
            </footer>
        </Dialog>
    );
}

interface ExposureProps {
    readonly secret: Schema<"Secret">;
    readonly onClose: () => void;
}

/** Converts every variable that refers to a secret, after finding them. */
export function ExposureDialog({secret, onClose}: ExposureProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(referencesQuery(id, secret.id));

    // The first answer decides, because the conversion itself empties the list while its dialog is open.
    const [entries, setEntryIds] = useState<readonly string[]>();

    if (entries === undefined && data !== undefined) {
        setEntryIds(data.map(entry => entry.id));
    }

    if (entries !== undefined && entries.length > 0) {
        return <ConversionDialog target="plaintext" entries={entries} onClose={onClose} />;
    }

    return (
        <Dialog open title="Turn into plaintext" onClose={onClose}>
            <div className="px-5 pt-1 pb-5">
                {error !== null && <Failure error={error} subject="its variables" retry={refetch} />}
                {error === null && data === undefined && <Pending rows={2} />}
                {data !== undefined && (
                    <p className="text-ink-soft">
                        No published variable that you can read refers to {secret.name}, so there is nothing to convert.
                    </p>
                )}
            </div>
        </Dialog>
    );
}
