import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {listApplications, type ScopeNode} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery, draftQuery, releaseQuery, targetsQuery, templatesQuery} from "@/api/queries";
import {useWorkspace, type Environment, type Workspace} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";
import {countNoun} from "@/features/groups/group-text";
import {DeployDialog} from "@/features/releases/deploy-dialog";
import {parseLabels} from "@/features/scopes/target-dialog";
import {Button, buttonClass} from "@/ui/button";
import {Checkbox, Choice, Field, Input, Select, Textarea} from "@/ui/field";
import {Icon, type IconName} from "@/ui/icon";
import {Callout, Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Page} from "@/ui/page";
import {Glyph} from "@/ui/status";
import {SearchField} from "@/ui/toolbar";

import {findMachines, listLabels} from "./create-machines";

type Target = Schema<"Target">;

/** Whether somebody can add an instance anywhere, by an application that exists or by a new one. */
export function mayCreate({holds}: Pick<Workspace, "holds">): boolean {
    return holds("target.write") || (holds("scope.manage") && holds("config.write"));
}

/**
 * Leads from an application, or a template for a new one, to its instances. The address holds the application, the
 * draft of a new one, and whether the count is saved, so that somebody can leave to publish and come back.
 */
export function CreatePage(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {scope: applicationId = "", item: draftId, show} = useSearch({strict: false});
    const node: ScopeNode | undefined = workspace.findScope(applicationId);

    if (!mayCreate(workspace)) {
        return (
            <Page title="New instance" crumbs={[]}>
                <Empty title="You cannot add instances">
                    This needs a role that may change where applications run. Somebody who manages access here can give
                    you one.
                </Empty>
            </Page>
        );
    }

    if (node?.scope.kind !== "application") {
        return (
            <Page title="New instance" crumbs={[]}>
                <Steps current={0} />
                <StartStep />
            </Page>
        );
    }

    return (
        <Page title="New instance" crumbs={[]}>
            <Steps current={show === "placed" ? 2 : 1} />
            {show === "placed"
                ? <FinishStep node={node} draftId={draftId} />
                : <PlaceStep key={node.scope.id} node={node} />}
        </Page>
    );
}

const STEPS = ["What runs", "Where it runs", "Publish and deploy"] as const;

function Steps({current}: {readonly current: number}): ReactElement {
    return (
        <ol className="mb-6 flex flex-wrap gap-x-6 gap-y-1 border-b border-rule pb-3">
            {STEPS.map((label, index) => (
                <li
                    key={label}
                    aria-current={index === current ? "step" : undefined}
                    className={index === current ? "font-semibold" : "text-ink-mute"}
                >
                    {index + 1}. {label}
                </li>
            ))}
        </ol>
    );
}

interface Entry {
    readonly key: string;
    readonly name: string;
    readonly note: string;
    readonly icon: IconName;
    readonly link: (content: ReactNode, className: string) => ReactElement;
}

interface EntryProps {
    readonly label: string;
    readonly entries: readonly Entry[];
}

const ROW = "flex min-h-10 items-center gap-3 border-b border-rule px-2 py-1.5 hover:bg-hover";

/** A list to pick from, with a search once it is too long to read. */
function EntryList({label, entries}: EntryProps): ReactElement {
    const [search, setSearch] = useState("");
    const needle: string = search.trim().toLowerCase();
    const shown: readonly Entry[] = entries.filter(({name, note}) => `${name} ${note}`.toLowerCase().includes(needle));

    return (
        <div className="max-w-2xl">
            {entries.length > 8 && (
                <div className="mb-2"><SearchField label={label} value={search} onChange={setSearch} /></div>
            )}
            {shown.length === 0
                ? <Empty title="Nothing matches" action={<Button onClick={() => setSearch("")}>Clear search</Button>} />
                : (
                    <ul aria-label={label} className="max-h-[28rem] overflow-y-auto border-t border-rule">
                        {shown.map(({key, name, note, icon, link}) => (
                            <li key={key}>
                                {link(
                                    <>
                                        <Icon name={icon} className="text-ink-mute" />
                                        <span className="min-w-0 flex-1">
                                            <span className="block font-medium break-words">{name}</span>
                                            {note !== "" && (
                                                <span className="block truncate text-note text-ink-mute">{note}</span>
                                            )}
                                        </span>
                                        <Icon name="right" className="text-ink-mute" />
                                    </>,
                                    ROW,
                                )}
                            </li>
                        ))}
                    </ul>
                )}
        </div>
    );
}

/** Where an application may be given instances by this person. */
function listPlaces({environments, can}: Workspace, scopeId: string): readonly Environment[] {
    return environments.filter(({id}) => can("target.write", {scopeId, environmentId: id}));
}

function StartStep(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {id, slug, tree, holds, findScope} = workspace;
    const creatable: boolean = holds("scope.manage") && holds("config.write");

    const applications: readonly ScopeNode[] = listApplications(tree.root)
        .filter(({scope}) => listPlaces(workspace, scope.id).length > 0);

    const [source, setSource] = useState<"application" | "template">(
        applications.length > 0 ? "application" : "template",
    );

    const templates = useQuery({...templatesQuery(id), enabled: creatable});

    return (
        <>
            {creatable && applications.length > 0 && (
                <div className="mb-4">
                    <Choice
                        label="What should run"
                        value={source}
                        options={[
                            {value: "application", label: "An existing application"},
                            {value: "template", label: "Something new"},
                        ]}
                        onChange={setSource}
                    />
                </div>
            )}
            {source === "application"
                ? (
                    <>
                        <p className="mb-3 max-w-2xl text-ink-soft">
                            Every instance of an application runs the same release. Choose the application that needs
                            another one.
                        </p>
                        <EntryList
                            label="Applications"
                            entries={applications.map(({scope}) => ({
                                key: scope.id,
                                name: scope.name,
                                note: findScope(scope.parentId ?? "")?.scope.name ?? "",
                                icon: "application",
                                link: (content, className) => (
                                    <Link
                                        to="/$workspace/instances/new"
                                        params={{workspace: slug}}
                                        search={previous => ({env: previous.env, scope: scope.id})}
                                        className={className}
                                    >
                                        {content}
                                    </Link>
                                ),
                            }))}
                        />
                    </>
                )
                : <TemplateChoice creatable={creatable} query={templates} />}
        </>
    );
}

interface TemplateProps {
    readonly creatable: boolean;
    readonly query: {
        readonly data: readonly Schema<"Template">[] | undefined;
        readonly error: Error | null;
        readonly refetch: () => unknown;
    };
}

function TemplateChoice({creatable, query: {data, error, refetch}}: TemplateProps): ReactElement {
    const {slug} = useWorkspace();

    if (!creatable) {
        return (
            <Empty title="No application can receive an instance">
                Creating an application needs a role that may manage groups and change configuration. Somebody who
                manages access here can give you one.
            </Empty>
        );
    }

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="the templates" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending rows={4} label="Loading templates" />;
    }

    const others: ReactElement = (
        <>
            <Link
                to="/$workspace/templates/import"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className={buttonClass(data.length === 0 ? "primary" : "plain")}
            >
                Import an Egg
            </Link>
            <Link
                to="/$workspace/applications"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className={buttonClass("plain")}
            >
                Set one up by hand
            </Link>
        </>
    );

    if (data.length === 0) {
        return (
            <Empty title="There is no template yet" action={others}>
                A template describes how one kind of application runs. Bring an Egg from Pterodactyl or Pelican, or
                create an application and configure it yourself.
            </Empty>
        );
    }

    return (
        <>
            <p className="mb-3 max-w-2xl text-ink-soft">
                Choose what to run. Its template asks for the few values it needs and creates an application, whose
                instances you add next.
            </p>
            <EntryList
                label="Templates"
                entries={data.map(({id, name, description}) => ({
                    key: id,
                    name,
                    note: description,
                    icon: "template",
                    link: (content, className) => (
                        <Link
                            to="/$workspace/templates/$templateId/apply"
                            params={{workspace: slug, templateId: id}}
                            search={previous => ({env: previous.env, show: "instance"})}
                            className={className}
                        >
                            {content}
                        </Link>
                    ),
                }))}
            />
            <p className="mt-5 mb-2 text-ink-soft">None of them fits?</p>
            <div className="flex flex-wrap gap-2">{others}</div>
        </>
    );
}

interface PlaceProps {
    readonly node: ScopeNode;
}

function PlaceStep({node}: PlaceProps): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {id, slug, environment} = workspace;
    const {scope} = node;
    const places: readonly Environment[] = listPlaces(workspace, scope.id);
    const targets = useQuery(targetsQuery(id, {applicationId: scope.id}));
    const navigate = useNavigate();
    const [only, ...others] = places;

    const chosen: Environment | undefined = places.find(place => place.id === environment?.id)
        ?? (others.length === 0 ? only : undefined);

    if (places.length === 0) {
        return (
            <Empty title={`You cannot add instances of ${scope.name}`}>
                Somebody who manages access here can give you a role that may change where it runs.
            </Empty>
        );
    }

    if (targets.error !== null && targets.data === undefined) {
        return <Failure error={targets.error} subject="where this application runs" retry={targets.refetch} />;
    }

    if (targets.data === undefined) {
        return <Pending rows={4} />;
    }

    return (
        <div className="grid max-w-2xl gap-5">
            <p>
                <span className="text-ink-mute">Application </span>
                <strong className="font-semibold">{scope.name}</strong>{" "}
                <Link
                    to="/$workspace/instances/new"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className="ml-2 inline-flex min-h-6 items-center underline decoration-edge underline-offset-3 hover:decoration-ink"
                >
                    Choose another
                </Link>
            </p>
            <Field label="Environment" hint="Configuration can differ in each environment.">
                {links => (
                    <Select
                        {...links}
                        className="max-w-72"
                        value={chosen?.slug ?? ""}
                        onChange={event => void navigate({
                            to: ".",
                            search: previous => ({...previous, env: event.target.value}),
                            replace: true,
                        })}
                    >
                        <option value="" disabled>Choose an environment</option>
                        {places.map(place => <option key={place.id} value={place.slug}>{place.name}</option>)}
                    </Select>
                )}
            </Field>
            {chosen !== undefined && (
                <PlaceForm
                    key={chosen.id}
                    node={node}
                    environment={chosen}
                    target={targets.data.find(({environmentId}) => environmentId === chosen.id)}
                />
            )}
        </div>
    );
}

interface FormProps extends PlaceProps {
    readonly environment: Environment;
    readonly target: Target | undefined;
}

const MOST = 1000;

function PlaceForm({node, environment, target}: FormProps): ReactElement {
    const {id, holds} = useWorkspace();
    const {scope} = node;
    const readable: boolean = holds("agent.read");
    const agents = useQuery({...agentsQuery(id), enabled: readable});

    const release = useQuery({
        ...releaseQuery(id, target?.activeReleaseId ?? ""),
        enabled: target?.activeReleaseId !== undefined,
    });

    const [count, setCount] = useState("1");
    const [named, setProvider] = useState<string>();
    const [rule, setRule] = useState<"any" | "labels">("any");
    const [ticked, setTicked] = useState<readonly string[]>([]);
    const [typed, setTyped] = useState("");
    const client = useQueryClient();
    const navigate = useNavigate();
    const running: number = target?.replicas ?? 0;
    const added: number = Number(count);
    const providers = [...new Set((agents.data ?? []).flatMap(agent => agent.providers.map(({name}) => name)))].sort();
    const provider: string = target?.provider ?? named ?? pickProvider(providers);
    const choices: readonly string[] = listLabels(agents.data ?? []);
    const written: string = rule === "any" ? "" : choices.length > 0 ? ticked.join("\n") : typed;
    const labels: Readonly<Record<string, string>> | undefined = target?.labels ?? parseLabels(written);
    const valid: boolean = Number.isInteger(added) && added >= 1 && running + added <= MOST;
    const incomplete: boolean = target === undefined && rule === "labels" && written.trim() === "";

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/workspaces/{workspaceId}/applications/{scopeId}/targets/{environmentId}", {
            params: {path: {workspaceId: id, scopeId: scope.id, environmentId: environment.id}},
            body: {
                replicas: running + added,
                provider,
                labels: {...labels},
                maxUnavailable: target?.maxUnavailable ?? 1,
            },
        })),
        onSuccess: async () => {
            await client.invalidateQueries({
                queryKey: [id],
                predicate: ({queryKey: [, kind]}) => kind === "target" || kind === "instance" || kind === "capacity",
            });

            await navigate({
                to: ".",
                search: previous => ({...previous, env: environment.slug, show: "placed"}),
            });
        },
    });

    return (
        <form
            className="grid gap-5"
            onSubmit={event => {
                event.preventDefault();

                if (valid && labels !== undefined && !incomplete) {
                    mutation.mutate();
                }
            }}
        >
            <Field
                label="Instances to add"
                hint={running === 0
                    ? "Each one is a separate copy with its own files and ports."
                    : `${countNoun(running, "instance")} of ${scope.name} ${running === 1 ? "is" : "are"} set up in `
                        + `${environment.name} now.`}
                error={valid ? undefined : `Use a whole number. An application has at most ${MOST} instances here.`}
            >
                {links => (
                    <Input
                        {...links}
                        required
                        type="number"
                        min={1}
                        max={MOST - running}
                        className="max-w-32"
                        value={count}
                        onChange={event => setCount(event.target.value)}
                    />
                )}
            </Field>
            {target === undefined && providers.length > 1 && (
                <Field label="Runs with" hint="What starts the application on the machine.">
                    {links => (
                        <Select
                            {...links}
                            className="max-w-72"
                            value={provider}
                            onChange={event => setProvider(event.target.value)}
                        >
                            {providers.map(name => <option key={name} value={name}>{nameProvider(name)}</option>)}
                        </Select>
                    )}
                </Field>
            )}
            <section aria-label="Machine" className="grid gap-2">
                <h2 className="font-medium">Machine</h2>
                {target === undefined
                    ? (
                        <>
                            <Choice
                                label="Machine"
                                value={rule}
                                options={[
                                    {value: "any", label: "Any suitable machine"},
                                    {value: "labels", label: "Only some machines"},
                                ]}
                                onChange={setRule}
                            />
                            {rule === "labels" && choices.length > 0 && (
                                <div role="group" aria-label="Labels" className="grid gap-1.5">
                                    {choices.map(label => (
                                        <Checkbox
                                            key={label}
                                            label={label}
                                            checked={ticked.includes(label)}
                                            onChange={next => setTicked(next
                                                ? [...ticked.filter(item => !sharesKey(item, label)), label]
                                                : ticked.filter(item => item !== label))}
                                        />
                                    ))}
                                </div>
                            )}
                            {rule === "labels" && choices.length === 0 && (
                                <Field
                                    label="Labels of the machines"
                                    hint="Write each one as name=value on its own line."
                                    error={labels === undefined ? "Write each label as name=value." : undefined}
                                >
                                    {links => (
                                        <Textarea
                                            {...links}
                                            code
                                            rows={2}
                                            value={typed}
                                            onChange={event => setTyped(event.target.value)}
                                        />
                                    )}
                                </Field>
                            )}
                        </>
                    )
                    : (
                        <p className="text-ink-soft">
                            {describeRule(target)} All instances of {scope.name} in {environment.name} share this rule.
                        </p>
                    )}
                {agents.data !== undefined && labels !== undefined && !incomplete && (
                    <MachineNote agents={agents.data} provider={provider} labels={labels} />
                )}
                {agents.data === undefined && agents.error !== null && (
                    <p className="text-ink-mute">The machines could not be loaded. You can still continue.</p>
                )}
                {!readable && (
                    <p className="text-ink-mute">Your roles do not show you which machines there are.</p>
                )}
            </section>
            <Callout>
                {target?.activeReleaseId === undefined
                    ? "Nothing starts yet. The next step shows what has to be published and deployed first."
                    : `${added === 1 ? "The new instance starts" : "The new instances start"} at once with the release `
                        + `that is active in ${environment.name}`
                        + `${release.data === undefined ? "" : `, revision ${release.data.revision}`}. `
                        + "Running instances are not touched."}
            </Callout>
            <Refusal error={mutation.error} />
            <div>
                <Button
                    type="submit"
                    tone="primary"
                    busy={mutation.isPending}
                    disabled={!valid || labels === undefined || incomplete}
                >
                    Add {valid ? countNoun(added, "instance") : "instances"}
                </Button>
            </div>
        </form>
    );
}

/** Two values for the same label can never both apply to one machine. */
function sharesKey(left: string, right: string): boolean {
    return left.slice(0, left.indexOf("=")) === right.slice(0, right.indexOf("="));
}

function pickProvider(providers: readonly string[]): string {
    return providers.includes("docker") ? "docker" : providers[0] ?? "docker";
}

function nameProvider(name: string): string {
    return name === "docker" ? "Docker" : name === "files" ? "Nothing, it only maintains files" : name;
}

function describeRule({labels}: Target): string {
    const pairs: readonly string[] = Object.entries(labels).map(([key, value]) => `${key}=${value}`);

    return pairs.length === 0 ? "Any suitable machine." : `Only machines with ${pairs.join(" and ")}.`;
}

interface MachineProps {
    readonly agents: readonly Schema<"Agent">[];
    readonly provider: string;
    readonly labels: Readonly<Record<string, string>>;
}

function MachineNote({agents, provider, labels}: MachineProps): ReactElement {
    const {slug} = useWorkspace();
    const machines: readonly string[] = findMachines(agents, provider, labels).map(({name}) => name);

    if (machines.length > 0) {
        return (
            <p className="text-ink-soft">
                Runtime places each instance where there is room:{" "}
                {new Intl.ListFormat("en-AU", {type: "disjunction"}).format(machines)}.
            </p>
        );
    }

    return (
        <Callout tone="warning">
            No machine can take an instance like this now. It waits until one can.{" "}
            <Link
                to="/$workspace/agents"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className="underline underline-offset-3"
            >
                Show the machines
            </Link>
        </Callout>
    );
}

interface TaskProps {
    readonly done: boolean;
    readonly title: string;
    readonly children?: ReactNode;
}

function Task({done, title, children}: TaskProps): ReactElement {
    return (
        <li className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 border-b border-rule py-3">
            <span className="mt-1"><Glyph tone={done ? "settled" : "waiting"} /></span>
            <div>
                <p className={done ? "" : "font-semibold"}>
                    {title}
                    <span className="sr-only">{done ? " (done)" : " (to do)"}</span>
                </p>
                {children !== undefined && <div className="mt-1 max-w-xl text-ink-soft">{children}</div>}
            </div>
        </li>
    );
}

interface FinishProps extends PlaceProps {
    readonly draftId: string | undefined;
}

/** What still separates the new instances from running. */
function FinishStep({node, draftId = ""}: FinishProps): ReactElement {
    const {id, slug, environment, environments, can} = useWorkspace();
    const {scope} = node;
    const [deploying, setDeployOpen] = useState(false);
    const place: Environment | undefined = environment ?? environments[0];
    const filter = {applicationId: scope.id, environmentId: place?.id};
    const targets = useQuery(targetsQuery(id, filter));
    const {draft: working, changes} = useDraft();
    const named = useQuery({...draftQuery(id, draftId), enabled: draftId !== ""});
    const own: Schema<"Draft"> | undefined = changes.some(({scopeId}) => scopeId === scope.id) ? working : undefined;
    const draft: Schema<"Draft"> | undefined = named.data ?? own;

    if (targets.error !== null && targets.data === undefined) {
        return <Failure error={targets.error} subject="the new instances" retry={targets.refetch} />;
    }

    if (targets.data === undefined || place === undefined || (draftId !== "" && named.isLoading)) {
        return <Pending rows={4} />;
    }

    const [target] = targets.data;
    const active: boolean = target?.activeReleaseId !== undefined;
    const waiting: boolean = draft?.state === "open" || draft?.state === "submitted";
    const deployable: boolean = can("deployment.create", {scopeId: scope.id, environmentId: place.id});
    const instances: string = countNoun(target?.replicas ?? 0, "instance");

    return (
        <div className="max-w-2xl">
            <h2 className="text-lead font-semibold">
                {active
                    ? "The new instances are starting"
                    : `${waiting ? "Two steps are" : "One step is"} left before anything runs`}
            </h2>
            <ol className="mt-2 border-t border-rule">
                <Task done title={`${scope.name} has ${instances} in ${place.name}`} />
                {draft !== undefined && (
                    <Task
                        done={!waiting}
                        title={waiting ? "Publish how it runs" : `“${draft.title}” is ${draft.state}`}
                    >
                        {waiting && (
                            <>
                                <p>
                                    {draft.state === "submitted"
                                        ? "The configuration is in a change request and waits for approval."
                                        : `The configuration is in your draft “${draft.title}”. No machine receives it `
                                            + "before you have reviewed and published it."}
                                </p>
                                <Link
                                    to="/$workspace/drafts/$draftId"
                                    params={{workspace: slug, draftId: draft.id}}
                                    search={previous => ({env: previous.env})}
                                    className={`mt-2 ${buttonClass(active ? "plain" : "primary")}`}
                                >
                                    Review and publish
                                </Link>
                            </>
                        )}
                    </Task>
                )}
                <Task done={active} title={active ? `A release is active in ${place.name}` : "Deploy it"}>
                    {active
                        ? "New instances start with it by themselves. That takes a moment for the first download."
                        : (
                            <>
                                <p>
                                    Deploying turns the published configuration into a release and starts {instances}
                                    {" "}with it.
                                    {waiting && " Publish first, and then come back here."}
                                </p>
                                {deployable
                                    ? (
                                        <Button
                                            className="mt-2"
                                            tone={waiting ? "plain" : "primary"}
                                            icon="deployment"
                                            disabled={waiting}
                                            onClick={() => setDeployOpen(true)}
                                        >
                                            Deploy to {place.name}
                                        </Button>
                                    )
                                    : (
                                        <p className="mt-1">
                                            Your roles do not allow you to deploy here. Ask somebody who may.
                                        </p>
                                    )}
                            </>
                        )}
                </Task>
            </ol>
            <div className="mt-5 flex flex-wrap gap-2">
                <Link
                    to="/$workspace/instances"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env, scope: scope.id})}
                    className={buttonClass(active && !waiting ? "primary" : "plain")}
                >
                    Show the instances
                </Link>
                <Link
                    to="/$workspace/scopes/$scopeId/$view"
                    params={{workspace: slug, scopeId: scope.id, view: "state"}}
                    search={previous => ({env: previous.env})}
                    className={buttonClass("plain")}
                >
                    Open {scope.name}
                </Link>
            </div>
            {deploying && <DeployDialog node={node} environment={place} onClose={() => setDeployOpen(false)} />}
        </div>
    );
}
