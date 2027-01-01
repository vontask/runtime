import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useRouterState} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {
    accessOverviewQuery,
    accessSummaryQuery,
    environmentsQuery,
    grantsQuery,
    instancesQuery,
    membersQuery,
    rolesQuery,
    selfAccessQuery,
    type AccessFilter,
} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {PERMISSION_GROUPS, ROLES} from "@/features/settings/roles";
import {readRole, RoleField} from "@/features/settings/role-field";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Select} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Callout, Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {ViewTabs} from "@/ui/view-tabs";
import {useToast} from "@/ui/toast";

import {
    describeMembership,
    describeReason,
    joiningPermissions,
    targetLabel,
} from "./access-text";

type Finding = Schema<"AccessFinding">;
type Summary = Schema<"AccessSummary">;
type PermissionValue = Schema<"Permission">;
type AccessFilterState = {
    readonly subjectId: string;
    readonly role: string;
    readonly permission: string;
    readonly scopeId: string;
    readonly groupId: string;
    readonly instanceId: string;
    readonly environmentId: string;
    readonly origin: string;
};

const EMPTY_FILTER: AccessFilterState = {
    subjectId: "", role: "", permission: "", scopeId: "", groupId: "", instanceId: "", environmentId: "", origin: "",
};

const PERMISSIONS: readonly PermissionValue[] = [
    ...new Set(PERMISSION_GROUPS.flatMap(group => group.items.map(([key]) => key))),
];

function toFilter(state: AccessFilterState): AccessFilter {
    return {
        ...(state.subjectId === "" ? {} : {subjectId: state.subjectId}),
        ...(state.role === "" ? {} : {role: state.role}),
        ...(state.permission === "" ? {} : {permission: state.permission as PermissionValue}),
        ...(state.scopeId === "" ? {} : {scopeId: state.scopeId}),
        ...(state.groupId === "" ? {} : {groupId: state.groupId}),
        ...(state.instanceId === "" ? {} : {instanceId: state.instanceId}),
        ...(state.environmentId === "" ? {} : {environmentId: state.environmentId}),
        ...(state.origin === "" ? {} : {origin: state.origin as Schema<"AccessOrigin">}),
    };
}

export function AccessPage(): ReactElement {
    const {id, slug, holds, environments, tree} = useWorkspace();
    const pathname: string = useRouterState({select: state => state.location.pathname});
    const self: boolean = pathname.endsWith("/access/self");
    const manages: boolean = holds("access.manage") || holds("audit.read");
    const [filters, setFilters] = useState<AccessFilterState>(EMPTY_FILTER);
    const [bulkOpen, setBulkOpen] = useState(false);
    const filter = toFilter(filters);

    const members = useQuery({...membersQuery(id), enabled: holds("access.manage")});
    const roles = useQuery({...rolesQuery(id), enabled: holds("access.manage")});
    const instances = useQuery({...instancesQuery(id), enabled: holds("instance.read")});
    const summary = useQuery({...accessSummaryQuery(id), enabled: manages && !self});

    const findings = useInfiniteQuery({
        ...accessOverviewQuery(id, filter), enabled: manages && !self,
    });

    const selfFindings = useInfiniteQuery({...selfAccessQuery(id, filter), enabled: self});

    const active = self ? selfFindings : findings;
    const items: readonly Finding[] = active.data?.pages.flatMap(page => page.items) ?? [];

    const scopes = useMemo(
        () => [...tree.nodes.values()].sort((left, right) => left.scope.path.localeCompare(right.scope.path)),
        [tree.nodes],
    );

    const instanceList: readonly Schema<"Instance">[] = instances.data ?? [];

    const tabs = (
        <ViewTabs
            label="Access"
            tabs={[
                {
                    key: "overview",
                    label: "Overview",
                    selected: !self,
                    link: {to: "/$workspace/access", params: {workspace: slug}},
                },
                {
                    key: "self",
                    label: "My access",
                    selected: self,
                    link: {to: "/$workspace/access/$view", params: {workspace: slug, view: "self"}},
                },
            ]}
        />
    );

    return (
        <Page
            title="Access"
            tabs={tabs}
            summary={self
                ? "What you can reach, and which grants give it to you. Group names you cannot read stay hidden."
                : "Who can reach what, from both directions, with the reasons behind every permission."}
            actions={!self && manages && (
                <>
                    <ExportButton workspace={id} filter={filter} />
                    <Button tone="primary" icon="add" onClick={() => setBulkOpen(true)}>Bulk change</Button>
                </>
            )}
        >
            {!self && manages && summary.data !== undefined && <SummaryStrip summary={summary.data} />}
            {!self && !manages && (
                <Callout tone="warning">
                    Reading the access of others needs the access.manage permission or the auditor role. You can
                    still open My access.
                </Callout>
            )}
            <Filters
                value={filters}
                self={self}
                onChange={next => setFilters(next)}
                members={holds("access.manage") ? members.data ?? [] : []}
                roles={roles.data?.items.filter(item => item.role === "custom") ?? []}
                scopes={scopes}
                instances={holds("instance.read") ? instanceList : []}
                environments={environments.map(item => ({id: item.id, name: item.name}))}
            />
            {self || manages ? (
                <section className="mt-6" aria-label="Findings">
                    {active.error !== null && (
                        <Failure
                            error={active.error}
                            subject="access findings"
                            retry={() => active.refetch()}
                        />
                    )}
                    {active.isPending && <Pending />}
                    {!active.isPending && active.error === null && items.length === 0 && (
                        <Empty title={self ? "You have no access yet" : "Nothing matches these filters"}>
                            {self
                                ? "Nobody has granted you a role in this workspace."
                                : "Change or clear the filters to widen the search."}
                        </Empty>
                    )}
                    {items.length > 0 && <FindingsTable items={items} />}
                    {active.data !== undefined && active.data.pages.some(page => page.incomplete) && (
                        <p className="mt-3 text-note text-warn">
                            Some findings are outside the scopes you can inspect or contain names you cannot see.
                        </p>
                    )}
                    <More query={active} label="Load more findings" />
                </section>
            ) : null}
            {bulkOpen && <BulkDialog onClose={() => setBulkOpen(false)} />}
        </Page>
    );
}

function SummaryStrip({summary}: {readonly summary: Summary}): ReactElement {
    const cards: readonly {readonly label: string; readonly value: string; readonly note: string}[] = [
        {
            label: "People without access",
            value: String(summary.peopleWithoutAccess),
            note: "Members with no grant",
        },
        {
            label: "Unused roles",
            value: String(summary.unusedRoles.length),
            note: summary.unusedRoles.length === 0
                ? "Every role is held"
                : summary.unusedRoles.map(role => role.name).join(", "),
        },
        {
            label: "Grants including future members",
            value: String(summary.futureMemberGrants),
            note: "On groups that include members or have a rule",
        },
        {
            label: "Waiting for approval",
            value: String(summary.waitingRequests),
            note: "Requests for included members",
        },
    ];

    return (
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
            {cards.map(card => (
                <div key={card.label} className="rounded-sm border border-rule bg-raised px-4 py-3">
                    <p className="text-note text-ink-mute">{card.label}</p>
                    <p className="mt-1 text-name font-semibold">{card.value}</p>
                    <p className="mt-1 text-note text-ink-soft">{card.note}</p>
                </div>
            ))}
        </div>
    );
}

interface FiltersProps {
    readonly value: AccessFilterState;
    readonly self: boolean;
    readonly members: readonly Schema<"Member">[];
    readonly roles: readonly Schema<"RoleDefinition">[];
    readonly scopes: readonly {readonly scope: Schema<"Scope">}[];
    readonly instances: readonly Schema<"Instance">[];
    readonly environments: readonly {readonly id: string; readonly name: string}[];
    readonly onChange: (value: AccessFilterState) => void;
}

function Filters(props: FiltersProps): ReactElement {
    const {value, self, members, roles, scopes, instances, environments, onChange} = props;
    const update = (field: keyof AccessFilterState, next: string): void => onChange({...value, [field]: next});
    const groups = scopes.filter(item => item.scope.kind !== "application");
    const changed = Object.values(value).some(item => item !== "");

    return (
        <Section
            title="Filters"
            note="The server filters before paginating, so every page has the same rules."
            actions={changed && <Button small onClick={() => onChange(EMPTY_FILTER)}>Clear filters</Button>}
        >
            <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                {!self && (
                    <Field label="Person">
                        {links => (
                            <Select
                                {...links}
                                value={value.subjectId}
                                onChange={event => update("subjectId", event.target.value)}
                            >
                                <option value="">Anyone</option>
                                {members.map(member => (
                                    <option key={member.userId} value={member.userId}>
                                        {member.name} ({member.email})
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                )}
                <Field label="Role">
                    {links => (
                        <Select {...links} value={value.role} onChange={event => update("role", event.target.value)}>
                            <option value="">Any role</option>
                            {Object.entries(ROLES).map(([key, role]) => (
                                <option key={key} value={key}>{role.label}</option>
                            ))}
                            {roles.map(role => (
                                <option key={role.id ?? role.name} value={role.name}>{role.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Permission">
                    {links => (
                        <Select
                            {...links}
                            value={value.permission}
                            onChange={event => update("permission", event.target.value)}
                        >
                            <option value="">Any permission</option>
                            {PERMISSIONS.map(permission => (
                                <option key={permission} value={permission}>{permission}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Origin">
                    {links => (
                        <Select
                            {...links}
                            value={value.origin}
                            onChange={event => update("origin", event.target.value)}
                        >
                            <option value="">Direct or mapped</option>
                            <option value="direct">Direct</option>
                            <option value="mapped">Mapped from a provider group</option>
                        </Select>
                    )}
                </Field>
                <Field label="Target scope">
                    {links => (
                        <Select
                            {...links}
                            value={value.scopeId}
                            onChange={event => update("scopeId", event.target.value)}
                        >
                            <option value="">Every scope</option>
                            {scopes.map(({scope}) => (
                                <option key={scope.id} value={scope.id}>
                                    {scope.kind === "root" ? "Whole workspace" : scope.path}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Group">
                    {links => (
                        <Select
                            {...links}
                            value={value.groupId}
                            onChange={event => update("groupId", event.target.value)}
                        >
                            <option value="">Every group</option>
                            {groups.map(({scope}) => (
                                <option key={scope.id} value={scope.id}>
                                    {scope.kind === "root" ? "Whole workspace" : scope.path}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Instance">
                    {links => (
                        <Select
                            {...links}
                            value={value.instanceId}
                            onChange={event => update("instanceId", event.target.value)}
                        >
                            <option value="">Every instance</option>
                            {instances.map(instance => (
                                <option key={instance.id} value={instance.id}>{instance.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Environment">
                    {links => (
                        <Select
                            {...links}
                            value={value.environmentId}
                            onChange={event => update("environmentId", event.target.value)}
                        >
                            <option value="">Every environment</option>
                            {environments.map(environment => (
                                <option key={environment.id} value={environment.id}>{environment.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
            </div>
        </Section>
    );
}

function FindingsTable({items}: {readonly items: readonly Finding[]}): ReactElement {
    return (
        <Ledger label="Access findings" columns={["Person", "Target", "Effective permissions", "Reasons"]}>
            {items.map(item => (
                <tr key={`${item.subject.kind}:${item.subject.id}:${item.target.kind}:${item.target.id}`}>
                    <Cell>
                        <span className="font-medium">{item.subject.name}</span>
                        <span className="block text-note text-ink-mute">
                            {item.subject.kind === "token" ? "API token" : "Person"}
                        </span>
                    </Cell>
                    <Cell label="Target">
                        <span className="font-medium">{targetLabel(item.target)}</span>
                        <span className="block text-note text-ink-mute">
                            {item.target.kind === "scope"
                                ? `${item.target.scopeKind ?? "scope"} scope`
                                : "Instance"}
                        </span>
                    </Cell>
                    <Cell label="Effective permissions">
                        {item.permissions.length === 0
                            ? <Status tone="waiting">No effective permissions</Status>
                            : <span className="break-words">{joiningPermissions(item.permissions)}</span>}
                    </Cell>
                    <Cell label="Reasons">
                        <ul className="grid gap-1.5">
                            {item.reasons.map((reason, index) => (
                                <li key={`${reason.grantId}:${reason.state}:${index}`}>
                                    <span className="block">{describeReason(reason)}</span>
                                    {reason.membership !== undefined && reason.membership.length > 0 && (
                                        <ul className="mt-0.5 grid gap-0.5 text-note text-ink-mute">
                                            {reason.membership.map((membership, step) => (
                                                <li key={`${membership.scope.id}:${membership.cause}:${step}`}>
                                                    {describeMembership(membership)}
                                                </li>
                                            ))}
                                        </ul>
                                    )}
                                </li>
                            ))}
                        </ul>
                    </Cell>
                </tr>
            ))}
        </Ledger>
    );
}

function ExportButton({workspace, filter}: {readonly workspace: string; readonly filter: AccessFilter}): ReactElement {
    const announce = useToast();

    async function download(): Promise<void> {
        const query = new URLSearchParams();

        query.set("format", "csv");

        for (const key of Object.keys(filter) as (keyof AccessFilter)[]) {
            const value: string | undefined = filter[key];

            if (value !== undefined && value !== "") {
                query.set(key, value);
            }
        }

        try {
            const response = await fetch(`/api/v1/workspaces/${workspace}/access/export?${query.toString()}`);

            if (!response.ok) {
                announce("The access export failed.", true);

                return;
            }

            const blob = await response.blob();
            const address = URL.createObjectURL(blob);
            const link = document.createElement("a");

            link.href = address;
            link.download = "access.csv";
            link.click();
            URL.revokeObjectURL(address);
        } catch {
            announce("The access export failed.", true);
        }
    }

    return <Button icon="download" onClick={() => void download()}>Export CSV</Button>;
}

type BulkMode = "add" | "remove";

function BulkDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id, tree, holds} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [mode, setMode] = useState<BulkMode>("add");
    const [role, setRole] = useState("viewer");
    const [environmentId, setEnvironmentId] = useState("");
    const [subjects, setSubjects] = useState<readonly string[]>([]);
    const [targets, setTargets] = useState<readonly string[]>([]);
    const [removals, setRemovals] = useState<readonly string[]>([]);
    const [preview, setPreview] = useState<Schema<"AccessBulkPreview">>();

    const members = useQuery({...membersQuery(id), enabled: holds("access.manage")});
    const grants = useQuery({...grantsQuery(id), enabled: holds("access.manage")});
    const environments = useQuery(environmentsQuery(id));

    const scopes = useMemo(
        () => [...tree.nodes.values()]
            .sort((left, right) => left.scope.path.localeCompare(right.scope.path)),
        [tree.nodes],
    );

    const changes: Schema<"AccessBulkChange"> = mode === "add"
        ? {
            add: [{
                subjects: subjects.map(subjectId => ({kind: "user" as const, id: subjectId})),
                targets: targets.map(scopeId => ({scopeId})),
                ...readRole(role),
                ...(environmentId === "" ? {} : {environmentId}),
            }],
        }
        : {remove: removals.map(grantId => ({grantId}))};

    const ready: boolean = mode === "add"
        ? subjects.length > 0 && targets.length > 0
        : removals.length > 0;

    const resetPreview = (): void => {
        setPreview(undefined);
        previewMutation.reset();
        applyMutation.reset();
    };

    const previewMutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/access/bulk/preview", {
            params: {path: {workspaceId: id}},
            body: {changes},
        })),
        onSuccess: result => setPreview(result),
    });

    const applyMutation = useMutation({
        mutationFn: () => {
            if (preview === undefined) {
                throw new Error("Preview the change first.");
            }

            return unwrap(api.POST("/workspaces/{workspaceId}/access/bulk/apply", {
                params: {path: {workspaceId: id}, header: {"Idempotency-Key": createKey()}},
                body: {changes, digest: preview.digest},
            }));
        },
        onSuccess: async result => {
            const {add, update, remove} = result.changes;

            announce(`Access updated: ${add} added, ${update} changed, ${remove} removed`);

            await Promise.all(["grant", "member", "instance_access", "group"].map(resource =>
                client.invalidateQueries({queryKey: [id, resource]})));

            onClose();
        },
    });

    function toggle(list: readonly string[], value: string): readonly string[] {
        return list.includes(value) ? list.filter(item => item !== value) : [...list, value];
    }

    function submit(): void {
        if (preview === undefined) {
            previewMutation.mutate();
        } else {
            applyMutation.mutate();
        }
    }

    return (
        <Dialog
            open
            wide
            title="Change access in bulk"
            summary="Preview what each person gains and loses before anything is saved."
            onClose={onClose}
        >
            <Form
                action={preview === undefined ? "Preview" : "Apply changes"}
                busy={previewMutation.isPending || applyMutation.isPending}
                blocked={!ready || preview?.approvalsRequired === true}
                error={previewMutation.error ?? applyMutation.error}
                onSubmit={submit}
                onCancel={onClose}
            >
                <Field label="Change">
                    {links => (
                        <Select
                            {...links}
                            value={mode}
                            onChange={event => {
                                setMode(event.target.value as BulkMode);
                                resetPreview();
                            }}
                        >
                            <option value="add">Add grants</option>
                            <option value="remove">Remove grants</option>
                        </Select>
                    )}
                </Field>
                {mode === "add" ? (
                    <>
                        <RoleField value={role} onChange={value => {
                            setRole(value);
                            resetPreview();
                        }} />
                        <Field label="Environment">
                            {links => (
                                <Select
                                    {...links}
                                    value={environmentId}
                                    onChange={event => {
                                        setEnvironmentId(event.target.value);
                                        resetPreview();
                                    }}
                                >
                                    <option value="">Every environment</option>
                                    {(environments.data ?? []).map(item => (
                                        <option key={item.id} value={item.id}>{item.name}</option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                        <fieldset className="grid gap-2">
                            <legend className="font-medium">People</legend>
                            <div className="max-h-40 overflow-y-auto rounded-sm border border-rule p-2.5">
                                <div className="grid gap-1 sm:grid-cols-2">
                                    {(members.data ?? []).map(member => (
                                        <Checkbox
                                            key={member.userId}
                                            label={member.name}
                                            note={member.email}
                                            checked={subjects.includes(member.userId)}
                                            onChange={() => {
                                                setSubjects(toggle(subjects, member.userId));
                                                resetPreview();
                                            }}
                                        />
                                    ))}
                                </div>
                            </div>
                        </fieldset>
                        <fieldset className="grid gap-2">
                            <legend className="font-medium">Targets</legend>
                            <div className="max-h-40 overflow-y-auto rounded-sm border border-rule p-2.5">
                                <div className="grid gap-1 sm:grid-cols-2">
                                    {scopes.map(({scope}) => (
                                        <Checkbox
                                            key={scope.id}
                                            label={scope.kind === "root" ? "Whole workspace" : scope.path}
                                            note={scope.kind}
                                            checked={targets.includes(scope.id)}
                                            onChange={() => {
                                                setTargets(toggle(targets, scope.id));
                                                resetPreview();
                                            }}
                                        />
                                    ))}
                                </div>
                            </div>
                        </fieldset>
                    </>
                ) : (
                    <fieldset className="grid gap-2">
                        <legend className="font-medium">Grants to remove</legend>
                        <div className="max-h-56 overflow-y-auto rounded-sm border border-rule p-2.5">
                            <div className="grid gap-1">
                                {(grants.data ?? []).map(grant => (
                                    <Checkbox
                                        key={grant.id}
                                        label={`${grant.subject.name} · ${grant.roleName ?? grant.role}`}
                                        note={tree.nodes.get(grant.scopeId)?.scope.path ?? "a scope you cannot see"}
                                        checked={removals.includes(grant.id)}
                                        onChange={() => {
                                            setRemovals(toggle(removals, grant.id));
                                            resetPreview();
                                        }}
                                    />
                                ))}
                            </div>
                        </div>
                    </fieldset>
                )}
                {preview !== undefined && (
                    <div className="grid gap-3 rounded-sm border border-rule bg-sunk p-3">
                        <div className="flex flex-wrap items-center gap-3">
                            <Status tone={preview.approvalsRequired ? "waiting" : "settled"}>
                                {preview.approvalsRequired
                                    ? "A policy requires approval; apply cannot continue"
                                    : "Ready to apply"}
                            </Status>
                            <span className="text-note text-ink-mute">
                                {preview.changes.add} added, {preview.changes.update} changed,{" "}
                                {preview.changes.remove} removed
                            </span>
                        </div>
                        {preview.people.length === 0
                            ? <p className="text-ink-soft">Nobody gains or loses effective permissions.</p>
                            : (
                                <ul className="grid gap-2">
                                    {preview.people.map(person => (
                                        <li key={`${person.subject.kind}:${person.subject.id}`}>
                                            <p className="font-medium">{person.subject.name}</p>
                                            {person.gains.map((gain, index) => (
                                                <p key={`gain:${gain.target.id}:${index}`} className="text-note">
                                                    Gains {joiningPermissions(gain.permissions)} on{" "}
                                                    {targetLabel(gain.target)}
                                                </p>
                                            ))}
                                            {person.loses.map((lose, index) => (
                                                <p key={`lose:${lose.target.id}:${index}`} className="text-note text-warn">
                                                    Loses {joiningPermissions(lose.permissions)} on{" "}
                                                    {targetLabel(lose.target)}
                                                </p>
                                            ))}
                                        </li>
                                    ))}
                                </ul>
                            )}
                    </div>
                )}
                {mode === "add" && (
                    <p className="text-note text-ink-mute">
                        {countNoun(subjects.length, "person")} and {countNoun(targets.length, "target")} chosen.
                    </p>
                )}
                {previewMutation.error === null && applyMutation.error === null && !ready && (
                    <Refusal error={new Error("Choose at least one person and one target.")} />
                )}
            </Form>
        </Dialog>
    );
}
