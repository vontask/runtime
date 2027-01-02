import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useEffect, useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {secretsQuery, versionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {PlaceField, type PlaceValue} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {DataTable, type Column} from "@/ui/data-table";
import {DetailPane, ListDetail} from "@/ui/detail-pane";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Textarea} from "@/ui/field";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Page} from "@/ui/page";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {EXPOSURE_PERMISSION} from "./conversion-access";
import {ExposureDialog} from "./conversion-dialog";

type Secret = Schema<"Secret">;

export function SecretsPage(): ReactElement {
    const {id, environment, findEnvironment, can, holds} = useWorkspace();
    const {data, error, refetch} = useQuery(secretsQuery(id));
    const [creating, setCreatorOpen] = useState(false);
    const [opened, setOpenedId] = useState<string>();
    const [exposed, setExposedSecret] = useState<Secret>();
    const [search, setSearch] = useState("");

    // A secret for every environment also applies in the one being viewed.
    const secrets: readonly Secret[] = (data ?? []).filter(({environmentId}) => environment === undefined
        || environmentId === undefined
        || environmentId === environment.id);

    const needle: string = search.trim().toLowerCase();
    const shown: readonly Secret[] = secrets.filter(secret => secret.name.toLowerCase().includes(needle));

    const columns: readonly Column<Secret>[] = [
        {
            key: "name",
            label: "Name",
            sort: secret => secret.name,
            render: secret => (
                <>
                    <button
                        type="button"
                        onClick={() => setOpenedId(secret.id)}
                        className="text-left font-medium break-all decoration-edge underline-offset-3 hover:underline"
                    >
                        {secret.name}
                    </button>
                    {secret.unused === true && <span className="ml-2 text-note text-ink-mute">Unused</span>}
                </>
            ),
        },
        {key: "place", label: "Belongs to", render: secret => <ScopeLink scopeId={secret.scopeId} />},
        {
            key: "environment",
            label: "Environment",
            above: "lg",
            sort: secret => findEnvironment(secret.environmentId)?.name,
            render: secret => findEnvironment(secret.environmentId)?.name ?? "All environments",
        },
        {
            key: "version",
            label: "Version",
            numeric: true,
            sort: secret => secret.latestVersion,
            render: secret => `v${secret.latestVersion}`,
        },
        {
            key: "changed",
            label: "Changed",
            sort: secret => secret.updatedAt,
            render: secret => <Moment at={secret.updatedAt} />,
        },
    ];

    const selected: Secret | undefined = data?.find(secret => secret.id === opened);

    const create: ReactElement | false = holds("secret.write") && (
        <Button tone="primary" icon="add" onClick={() => setCreatorOpen(true)}>New secret</Button>
    );

    return (
        <Page
            fill
            title="Secrets"
            actions={secrets.length > 0 && create}
        >
            <ListDetail
                name="secrets"
                label="Secret details"
                detail={selected === undefined
                    ? undefined
                    : <SecretDetail key={selected.id} secret={selected} onClose={() => setOpenedId(undefined)} />}
                onClose={() => setOpenedId(undefined)}
            >
                {error !== null && <Failure error={error} subject="secrets" retry={refetch} />}
                {data === undefined && error === null && <Pending />}
                {data !== undefined && secrets.length === 0 && (
                    <Empty
                        title={environment === undefined ? "No secrets" : `No secrets for ${environment.name}`}
                        action={create}
                    >
                        Store passwords, tokens, and keys here, then refer to them from a variable.
                    </Empty>
                )}
                {secrets.length > 0 && (
                    <>
                        <Toolbar label="Find secrets">
                            <SearchField
                                label="Search secrets"
                                placeholder="Name"
                                value={search}
                                onChange={setSearch}
                            />
                        </Toolbar>
                        {shown.length === 0
                            ? (
                                <Empty
                                    title="No secrets match"
                                    action={<Button onClick={() => setSearch("")}>Clear filters</Button>}
                                />
                            )
                            : (
                                <DataTable
                                    label="Secrets"
                                    rows={shown}
                                    columns={columns}
                                    identify={secret => secret.id}
                                    describe={secret => secret.name}
                                    order="name"
                                    menu={secret => (
                                        <>
                                            <Item icon="secret" onSelect={() => setOpenedId(secret.id)}>
                                                Show versions
                                            </Item>
                                            {can(EXPOSURE_PERMISSION, secret) && (
                                                <Item
                                                    icon="reveal"
                                                    note="In every variable that refers to it"
                                                    onSelect={() => setExposedSecret(secret)}
                                                >
                                                    Turn into plaintext
                                                </Item>
                                            )}
                                        </>
                                    )}
                                />
                            )}
                    </>
                )}
            </ListDetail>
            {creating && <CreateDialog onClose={() => setCreatorOpen(false)} />}
            {exposed !== undefined && <ExposureDialog secret={exposed} onClose={() => setExposedSecret(undefined)} />}
        </Page>
    );
}

interface CreateProps {
    /** The place that is chosen at first, instead of the workspace and the environment being viewed. */
    readonly place?: PlaceValue;
    readonly onDone?: (secret: Secret) => void;
    readonly onClose: () => void;
}

export function CreateDialog({place: initial, onDone, onClose}: CreateProps): ReactElement {
    const {id, tree, environment, can} = useWorkspace();
    const rootId: string = tree.root?.scope.id ?? "";
    const [name, setSecretName] = useState("");
    const [value, setSecretValue] = useState("");

    const [place, setSecretPlace] = useState<PlaceValue>(initial ?? {
        scopeId: can("secret.write") ? rootId : "",
        environmentId: can("secret.write") ? environment?.id : undefined,
    });

    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/secrets", {
            params: {path: {workspaceId: id}},
            body: {
                scopeId: place.scopeId,
                name: name.trim(),
                value,
                ...(place.environmentId === undefined ? {} : {environmentId: place.environmentId}),
            },
        })),
        onSuccess: async secret => {
            await client.invalidateQueries({queryKey: [id, "secret"]});

            announce(`${secret.name} saved`);

            onDone?.(secret);
            onClose();
        },
    });

    return (
        <Dialog open title="New secret" onClose={onClose}>
            <Form
                action="Save secret"
                busy={mutation.isPending}
                blocked={name.trim() === "" || value === "" || place.scopeId === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            code
                            maxLength={100}
                            value={name}
                            onChange={event => setSecretName(event.target.value)}
                        />
                    )}
                </Field>
                <PlaceField
                    value={place}
                    permission="secret.write"
                    hint="It can be used here and in everything below."
                    onChange={setSecretPlace}
                />
                <ValueField value={value} onChange={setSecretValue} />
            </Form>
        </Dialog>
    );
}

interface ValueProps {
    readonly value: string;
    readonly onChange: (value: string) => void;
}

function ValueField({value, onChange}: ValueProps): ReactElement {
    return (
        <Field label="Value" hint="Stored exactly as entered, including line breaks.">
            {links => (
                <Textarea
                    {...links}
                    code
                    rows={3}
                    autoComplete="off"
                    className="[-webkit-text-security:disc] focus:[-webkit-text-security:none]"
                    value={value}
                    onChange={event => onChange(event.target.value)}
                />
            )}
        </Field>
    );
}

interface SecretProps {
    readonly secret: Secret;
    readonly onClose: () => void;
}

const REVEAL_PERIOD = 30_000;

function SecretDetail({secret, onClose}: SecretProps): ReactElement {
    const {id, can} = useWorkspace();
    const {scopeId, environmentId, name} = secret;
    const versions = useQuery(versionsQuery(id, secret.id));
    const [replacing, setReplacementOpen] = useState(false);
    const [value, setReplacementValue] = useState("");
    const client = useQueryClient();
    const announce = useToast();

    const replacement = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/secrets/{secretId}/versions", {
            params: {path: {workspaceId: id, secretId: secret.id}},
            body: {value},
        })),
        onSuccess: async ({version}) => {
            setReplacementOpen(false);

            setReplacementValue("");

            announce(`${name} is now v${version}`);

            await client.invalidateQueries({queryKey: [id, "secret"]});
        },
    });

    // The value lives only in this mutation, so it never reaches the query cache.
    const {data: revealed, error: refusal, isPending: revealing, mutate: reveal, reset: conceal} = useMutation({
        mutationFn: (version: number) => unwrap(api.POST(
            "/workspaces/{workspaceId}/secrets/{secretId}/versions/{version}/reveal",
            {params: {path: {workspaceId: id, secretId: secret.id, version}}},
        )),
        gcTime: 0,
    });

    useEffect(() => {
        if (revealed === undefined) {
            return;
        }

        const timer = setTimeout(conceal, REVEAL_PERIOD);

        return () => clearTimeout(timer);
    }, [revealed, conceal]);

    function abandon(): void {
        setReplacementOpen(false);
        setReplacementValue("");

        replacement.reset();
    }

    return (
        <DetailPane
            title={name}
            summary={<>Belongs to <ScopeLink scopeId={scopeId} /></>}
            footer={can("secret.write", {scopeId, environmentId}) && (
                <Button tone="primary" icon="add" onClick={() => setReplacementOpen(true)}>New version</Button>
            )}
            onClose={onClose}
        >
            {versions.error !== null
                && <Failure error={versions.error} subject="versions" retry={versions.refetch} />}
            {versions.isPending && <Pending rows={2} />}
            <ul className="border-t border-edge">
                {versions.data?.map(({version, author, createdAt}) => (
                    <li key={version} className="border-b border-rule py-2">
                        <div className="flex min-h-7 items-center gap-3">
                            <span className="font-mono text-code font-semibold">v{version}</span>
                            <span className="min-w-0 flex-1 text-ink-soft">
                                <Moment at={createdAt} /> by {author.name}
                            </span>
                            {can("secret.reveal", {scopeId, environmentId}) && (
                                <Button
                                    small
                                    tone="quiet"
                                    icon="reveal"
                                    disabled={revealing}
                                    onClick={() => revealed?.version === version ? conceal() : reveal(version)}
                                >
                                    {revealed?.version === version ? "Hide" : "Reveal"}
                                </Button>
                            )}
                        </div>
                        {revealed?.version === version && (
                            <div className="mt-2"><Snippet value={revealed.value} label="Copy value" /></div>
                        )}
                    </li>
                ))}
            </ul>
            <Refusal error={refusal} />
            {can("secret.reveal", {scopeId, environmentId}) && (
                <p className="text-note text-ink-mute">
                    Revealing a value is recorded in the activity log. It hides again after 30 seconds.
                </p>
            )}
            <Dialog open={replacing} title={`New version of ${name}`} onClose={abandon}>
                <Form
                    action="Save version"
                    busy={replacement.isPending}
                    blocked={value === ""}
                    error={replacement.error}
                    onSubmit={() => replacement.mutate()}
                    onCancel={abandon}
                >
                    <ValueField value={value} onChange={setReplacementValue} />
                    <p className="text-ink-soft">
                        Applications keep the old value until you create a new release for them and deploy it.
                    </p>
                </Form>
            </Dialog>
        </DetailPane>
    );
}
