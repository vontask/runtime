import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {importProfilesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

type ImportProfile = Schema<"ImportProfile">;
type Step = Schema<"StorageStep">;

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "change" | "test" | "delete"; readonly profile: ImportProfile};

const NAME_PATTERN = /^[a-z0-9][a-z0-9-]{0,62}$/;

const STEP_LABELS: Readonly<Record<string, string>> = {list: "List objects", read: "Read an object"};

const OUTCOME_LABELS: Readonly<Record<Step["outcome"], string>> = {
    passed: "Passed",
    failed: "Failed",
    skipped: "Nothing to test",
    unsupported: "Not supported",
};

export function ImportPanel(): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(importProfilesQuery(id));
    const [intent, setIntent] = useState<Intent>();
    const profiles: readonly ImportProfile[] = data?.items ?? [];

    const create: ReactElement = (
        <Button tone="primary" icon="add" onClick={() => setIntent({kind: "create"})}>Add import profile</Button>
    );

    function close(): void {
        setIntent(undefined);
    }

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="import profiles" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    return (
        <>
            {profiles.length === 0 && (
                <Empty title="No import profiles" action={create}>
                    An import profile gives this workspace read access to S3-compatible storage of another system, such
                    as the backups of a panel or a DVC remote.
                </Empty>
            )}
            {profiles.length > 0 && (
                <Section
                    title="Import profiles"
                    note={"Anyone who may import in this workspace can read what these profiles reach. Runtime never "
                        + "writes to this storage."}
                    actions={create}
                >
                    <Ledger label="Import profiles" columns={["Name", "Location", "Last test", "Changed", ""]}>
                        {profiles.map(profile => (
                            <tr key={profile.id}>
                                <Cell><span className="font-semibold break-all">{profile.name}</span></Cell>
                                <Cell label="Location">
                                    <span className="font-mono text-code break-all">
                                        {profile.prefix === "" ? profile.bucket : `${profile.bucket}/${profile.prefix}`}
                                    </span>
                                    <span className="block text-note break-all text-ink-mute">
                                        {profile.endpoint ?? `Amazon S3, ${profile.region}`}
                                    </span>
                                </Cell>
                                <Cell label="Last test"><LastTest profile={profile} /></Cell>
                                <Cell label="Changed"><Moment at={profile.updatedAt} /></Cell>
                                <Cell>
                                    <Menu
                                        trigger={(
                                            <Button
                                                small
                                                tone="quiet"
                                                icon="more"
                                                aria-label={`Actions for ${profile.name}`}
                                            />
                                        )}
                                    >
                                        <Item icon="check" onSelect={() => setIntent({kind: "test", profile})}>
                                            Test
                                        </Item>
                                        <Item icon="settings" onSelect={() => setIntent({kind: "change", profile})}>
                                            Change
                                        </Item>
                                        <Item
                                            danger
                                            icon="remove"
                                            onSelect={() => setIntent({kind: "delete", profile})}
                                        >
                                            Delete
                                        </Item>
                                    </Menu>
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                </Section>
            )}
            {intent?.kind === "create" && <ProfileDialog profile={undefined} onClose={close} />}
            {intent?.kind === "change" && <ProfileDialog profile={intent.profile} onClose={close} />}
            {intent?.kind === "test" && <TestDialog profile={intent.profile} onClose={close} />}
            {intent?.kind === "delete" && <DeleteDialog profile={intent.profile} onClose={close} />}
        </>
    );
}

function LastTest({profile: {testedAt, passed}}: {readonly profile: ImportProfile}): ReactElement {
    if (testedAt === undefined) {
        return <span className="text-ink-mute">Not tested</span>;
    }

    return (
        <>
            <Status tone={passed === true ? "settled" : "failed"}>{passed === true ? "Passed" : "Failed"}</Status>
            <span className="block text-note text-ink-mute"><Moment at={testedAt} /></span>
        </>
    );
}

interface ProfileProps {
    /** Undefined adds one. */
    readonly profile: ImportProfile | undefined;
    readonly onClose: () => void;
}

function ProfileDialog({profile, onClose}: ProfileProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [name, setName] = useState(profile?.name ?? "");
    const [endpoint, setEndpoint] = useState(profile?.endpoint ?? "");
    const [region, setRegion] = useState(profile?.region ?? "us-east-1");
    const [bucket, setBucket] = useState(profile?.bucket ?? "");
    const [prefix, setPrefix] = useState(profile?.prefix ?? "");
    const [pathStyle, setPathStyle] = useState(profile?.pathStyle ?? false);
    const [accessKeyId, setAccessKeyId] = useState("");
    const [secretAccessKey, setSecretAccessKey] = useState("");

    const moved: boolean = profile !== undefined && (
        endpoint.trim() !== (profile.endpoint ?? "") || region.trim() !== profile.region
        || bucket.trim() !== profile.bucket || prefix.trim() !== profile.prefix || pathStyle !== profile.pathStyle
    );

    // The server refuses a new location without the credentials, which were given for the previous one.
    const credentialed: boolean = profile === undefined || moved || accessKeyId !== "" || secretAccessKey !== "";
    const incomplete: boolean = credentialed && (accessKeyId === "" || secretAccessKey === "");

    const mutation = useMutation({
        mutationFn: () => {
            const location = {
                endpoint: endpoint.trim(),
                region: region.trim(),
                bucket: bucket.trim(),
                prefix: prefix.trim(),
                pathStyle,
            };

            const credentials = {accessKeyId, secretAccessKey};

            if (profile === undefined) {
                return unwrap(api.POST("/workspaces/{workspaceId}/import-profiles", {
                    params: {path: {workspaceId: id}},
                    body: {name, ...location, ...credentials},
                }));
            }

            return unwrap(api.PATCH("/workspaces/{workspaceId}/import-profiles/{importProfileId}", {
                params: {path: {workspaceId: id, importProfileId: profile.id}},
                body: {name, ...(credentialed ? {...location, ...credentials} : {})},
            }));
        },
        // Nothing keeps the credentials after the dialog has closed.
        gcTime: 0,
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "import_profile"]});

            announce(profile === undefined ? `${name} added` : `${name} changed`);

            onClose();
        },
    });

    return (
        <Dialog
            open
            wide
            title={profile === undefined ? "Add import profile" : `Change ${profile.name}`}
            summary="Needs a recent sign-in. A key that can list the bucket and read its objects is sufficient."
            onClose={onClose}
        >
            <Form
                action={profile === undefined ? "Add import profile" : "Save changes"}
                busy={mutation.isPending}
                blocked={!NAME_PATTERN.test(name) || region.trim() === "" || bucket.trim() === "" || incomplete}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field
                    label="Name"
                    hint="Lowercase letters, digits, and hyphens."
                    error={name === "" || NAME_PATTERN.test(name)
                        ? undefined
                        : "Use at most 63 lowercase letters, digits, and hyphens."}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            autoFocus
                            autoCapitalize="none"
                            maxLength={63}
                            value={name}
                            onChange={event => setName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Endpoint" hint="Leave this empty for Amazon S3.">
                    {links => (
                        <Input
                            {...links}
                            code
                            autoCapitalize="none"
                            placeholder="https://s3.example.com"
                            value={endpoint}
                            onChange={event => setEndpoint(event.target.value)}
                        />
                    )}
                </Field>
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Bucket">
                        {links => (
                            <Input
                                {...links}
                                code
                                autoCapitalize="none"
                                maxLength={63}
                                value={bucket}
                                onChange={event => setBucket(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Region">
                        {links => (
                            <Input
                                {...links}
                                code
                                autoCapitalize="none"
                                maxLength={50}
                                value={region}
                                onChange={event => setRegion(event.target.value)}
                            />
                        )}
                    </Field>
                </div>
                <Field
                    label="Prefix (optional)"
                    hint="Runtime reads only below this prefix. Keys in imports are relative to it."
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            autoCapitalize="none"
                            maxLength={512}
                            value={prefix}
                            onChange={event => setPrefix(event.target.value)}
                        />
                    )}
                </Field>
                <Checkbox
                    label="Path-style addresses"
                    note="Most self-hosted servers need this."
                    checked={pathStyle}
                    onChange={setPathStyle}
                />
                {moved && (
                    <Callout>
                        Enter both credentials again, because the stored ones were given for the previous location.
                    </Callout>
                )}
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field
                        label="Access key ID"
                        hint={profile === undefined || moved
                            ? undefined
                            : "Leave both fields empty to keep the stored ones."}
                    >
                        {links => (
                            <Input
                                {...links}
                                code
                                autoCapitalize="none"
                                maxLength={256}
                                value={accessKeyId}
                                onChange={event => setAccessKeyId(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Secret access key" hint="Stored encrypted and never shown again.">
                        {links => (
                            <Input
                                {...links}
                                type="password"
                                autoComplete="new-password"
                                maxLength={1024}
                                value={secretAccessKey}
                                onChange={event => setSecretAccessKey(event.target.value)}
                            />
                        )}
                    </Field>
                </div>
            </Form>
        </Dialog>
    );
}

interface ActionProps {
    readonly profile: ImportProfile;
    readonly onClose: () => void;
}

function TestDialog({profile, onClose}: ActionProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/import-profiles/{importProfileId}/test", {
            params: {path: {workspaceId: id, importProfileId: profile.id}},
        })),
        onSuccess: () => client.invalidateQueries({queryKey: [id, "import_profile"]}),
    });

    const steps: readonly Step[] = mutation.data?.steps ?? [];

    return (
        <Dialog
            open
            title={`Test ${profile.name}`}
            summary="Runtime lists the storage below the prefix and reads one byte of the first object."
            onClose={onClose}
        >
            <div className="grid gap-4 px-5 pt-1 pb-5">
                <Refusal error={mutation.error ?? undefined} />
                {steps.length > 0 && (
                    <ul className="grid gap-3" aria-label="Test results">
                        {steps.map(step => (
                            <li key={step.name}>
                                <Status tone={describeTone(step.outcome)}>
                                    {STEP_LABELS[step.name] ?? step.name}: {OUTCOME_LABELS[step.outcome]}
                                </Status>
                                {step.message !== undefined && (
                                    <span className="block text-note text-ink-soft">{step.message}</span>
                                )}
                            </li>
                        ))}
                    </ul>
                )}
                <div className="flex justify-end gap-2">
                    <Button onClick={onClose}>Close</Button>
                    <Button tone="primary" busy={mutation.isPending} onClick={() => mutation.mutate()}>
                        {steps.length > 0 ? "Test again" : "Run test"}
                    </Button>
                </div>
            </div>
        </Dialog>
    );
}

function describeTone(outcome: Step["outcome"]): "settled" | "failed" | "idle" {
    switch (outcome) {
        case "passed":
            return "settled";
        case "failed":
            return "failed";
        default:
            return "idle";
    }
}

function DeleteDialog({profile, onClose}: ActionProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/import-profiles/{importProfileId}", {
            params: {path: {workspaceId: id, importProfileId: profile.id}},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "import_profile"]});

            announce(`${profile.name} deleted`);

            onClose();
        },
    });

    return (
        <Dialog open title={`Delete ${profile.name}?`} onClose={onClose}>
            <Form
                action="Delete import profile"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Runtime forgets the credentials, and the files in the storage remain. This is refused while an
                    unfinished import or an external backup still needs the profile.
                </p>
            </Form>
        </Dialog>
    );
}
