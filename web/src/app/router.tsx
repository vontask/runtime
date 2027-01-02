import {useQuery} from "@tanstack/react-query";
import {createRootRoute, createRoute, createRouter, Link, Outlet, useParams} from "@tanstack/react-router";
import type {ErrorComponentProps} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {ApiError} from "@/api/client";
import {principalQuery} from "@/api/queries";
import {AccessPage} from "@/features/access/access-page";
import {AssetsPage} from "@/features/assets/assets-page";
import {BackupsPage} from "@/features/backups/backups-page";
import {DatastoresPage} from "@/features/datastores/datastores-page";
import {BulkPage, BulksPage} from "@/features/bulk/bulk-pages";
import {ChangesPage} from "@/features/drafts/changes-page";
import {DraftPage} from "@/features/drafts/draft-page";
import {RevisionPage} from "@/features/drafts/revision-page";
import {AgentPage} from "@/features/fleet/agent-page";
import {AgentsPage} from "@/features/fleet/agents-page";
import {DeploymentPage, DeploymentsPage, OperationPage} from "@/features/fleet/deployment-pages";
import {CreatePage} from "@/features/fleet/create-page";
import {InstancesPage} from "@/features/fleet/instances-page";
import {RetainedPage} from "@/features/fleet/retained-page";
import {EditorPage} from "@/features/governance/editor-page";
import {ProposalPage} from "@/features/governance/proposal-page";
import {MonitoringPage} from "@/features/monitoring/monitoring-page";
import {ActivityPage} from "@/features/history/activity-page";
import {AccountPage} from "@/features/identity/account-page";
import {ResetPage} from "@/features/identity/reset-page";
import {SetupPage} from "@/features/identity/setup-page";
import {SignInPage} from "@/features/identity/sign-in-page";
import {WelcomePage} from "@/features/identity/welcome-page";
import {ChangePage} from "@/features/loop/change-page";
import {LoopPage} from "@/features/loop/loop-page";
import {OverviewPage} from "@/features/overview/overview-page";
import {RecoveryPage} from "@/features/mirror/recovery-page";
import {PanelImportPage} from "@/features/panels/import-page";
import {PanelsPage} from "@/features/panels/panels-page";
import {ReleasePage} from "@/features/releases/release-page";
import {ScopePage} from "@/features/scopes/scope-page";
import {CredentialProvider} from "@/features/secrets/credential-gate";
import {SecretsPage} from "@/features/secrets/secrets-page";
import {ActivationDetailPage} from "@/features/extensions/activations/activation-detail-page";
import {PluginManagementPage} from "@/features/extensions/activations/plugin-management-page";
import {PluginPageRoute} from "@/features/extensions/placement/plugin-slot";
import {SafeModeBanner} from "@/features/extensions/safe-mode-banner";
import {InstancePage} from "@/features/sessions/instance-page";
import {SettingsPage} from "@/features/settings/settings-page";
import {ApplyPage} from "@/features/templates/apply-page";
import {EditPage} from "@/features/templates/edit-page";
import {ImportPage} from "@/features/templates/import-page";
import {ListPage} from "@/features/templates/list-page";
import {TemplatePage} from "@/features/templates/template-page";
import {TransfersPage} from "@/features/transfers/transfers-page";
import {RunPage} from "@/features/updates/run-page";
import {WorkflowPage, WorkflowRunPage} from "@/features/workflows/workflow-page";
import {WorkflowsPage} from "@/features/workflows/workflows-page";
import {buttonClass} from "@/ui/button";
import {useInteractionGuard} from "@/ui/interaction";
import {Failure} from "@/ui/notice";

import {ApplicationsPage} from "./applications-page";
import {Shell} from "./shell";
import {WorkspaceProvider} from "./workspace";

interface AddressSearch {
    /** The slug of the environment being viewed. */
    readonly env?: string;
    /** The configuration entry open on a scope. */
    readonly item?: string;
    /** The folder open among an instance's files. */
    readonly path?: string;
    /** The name of the file open in that folder. */
    readonly file?: string;
    /** The volume whose files are open, instead of the live directory. */
    readonly volume?: string;
    /** The version of a template that is open, instead of the newest one. */
    readonly version?: number;
    /** The states that a list shows, as a name that the list itself defines. */
    readonly state?: string;
    /** The group or application that a list of the whole workspace is limited to. */
    readonly scope?: string;
    /** Text that the listed paths contain. */
    readonly search?: string;
    /** Which of several lists about one subject is open. */
    readonly show?: string;
    /** Filters of the activity, beside the outcome in `state` and the place in `scope`. Days are calendar days. */
    readonly person?: string;
    readonly actor?: string;
    readonly action?: string;
    readonly environment?: string;
    readonly resource?: string;
    readonly request?: string;
    readonly from?: string;
    readonly until?: string;
}

function readText(value: unknown): string | undefined {
    if (typeof value === "string" && value !== "") {
        return value;
    }

    // The router parses `env=1` as a number, but a slug may consist of digits.
    return typeof value === "number" ? String(value) : undefined;
}

function readCount(value: unknown): number | undefined {
    const count: number = Number(value);

    return Number.isSafeInteger(count) && count > 0 ? count : undefined;
}

/** Parameters whose name says all that there is to know about them. */
const TEXTS = [
    "env", "item", "path", "file", "volume", "state", "scope", "search", "show",
    "person", "actor", "action", "environment", "resource", "request", "from", "until",
] as const;

function readAddress(parameters: Record<string, unknown>): AddressSearch {
    const number: number | undefined = readCount(parameters["version"]);

    const texts = TEXTS.map(key => [key, readText(parameters[key])] as const)
        .filter(([, text]) => text !== undefined);

    return {
        ...Object.fromEntries(texts),
        ...(number === undefined ? {} : {version: number}),
    };
}

interface FailureSearch {
    /** The code of a failed sign-in through an identity provider. */
    readonly error?: string;
}

interface EntranceSearch extends FailureSearch {
    readonly next?: string;
}

function readError(search: Record<string, unknown>): FailureSearch {
    const error: string | undefined = readText(search["error"]);

    return error === undefined ? {} : {error};
}

function WorkspaceLayout(): ReactElement | null {
    const {workspace: slug} = useParams({strict: false});
    const {data, error, refetch} = useQuery(principalQuery);

    if (error !== null && data === undefined) {
        return (
            <div className="flex min-h-dvh flex-col bg-ground">
                <SafeModeBanner />
                <main className="p-6"><Failure error={error} subject="your account" retry={refetch} /></main>
            </div>
        );
    }

    if (data === undefined) {
        return null;
    }

    const access = data.workspaces.find(workspace => workspace.slug === slug);

    if (access === undefined) {
        return <Missing subject="this workspace" />;
    }

    return (
        <WorkspaceProvider key={access.workspaceId} access={access} principal={data}>
            <CredentialProvider>
                <Shell />
            </CredentialProvider>
        </WorkspaceProvider>
    );
}

function Missing({subject = "this page"}: {readonly subject?: string}): ReactElement {
    return (
        <div className="flex min-h-dvh flex-col bg-ground">
            <SafeModeBanner />
            <main className="p-6">
                <Failure error={new ApiError("not_found", "", 404)} subject={subject} />
                <Link to="/" className={buttonClass()}>Go to your workspace</Link>
            </main>
        </div>
    );
}

function Crash({error, reset}: ErrorComponentProps): ReactElement {
    return (
        <div className="flex min-h-dvh flex-col bg-ground">
            <SafeModeBanner />
            <main className="p-6"><Failure error={error} subject="this page" retry={reset} /></main>
        </div>
    );
}

/** Holds every page, including the ones before sign-in. */
function Root(): ReactElement {
    useInteractionGuard();

    return <Outlet />;
}

const root = createRootRoute({component: Root, notFoundComponent: () => <Missing />});

const welcome = createRoute({getParentRoute: () => root, path: "/", component: WelcomePage});
const setup = createRoute({getParentRoute: () => root, path: "/setup", component: SetupPage});

const entrance = createRoute({
    getParentRoute: () => root,
    path: "/sign-in",
    component: SignInPage,
    validateSearch: (search: Record<string, unknown>): EntranceSearch => {
        const next: string | undefined = readText(search["next"]);

        return {...(next === undefined ? {} : {next}), ...readError(search)};
    },
});

/** A workspace's slug never starts with a hyphen, so these addresses cannot hide one. */
const account = createRoute({
    getParentRoute: () => root,
    path: "/-/account",
    component: AccountPage,
    validateSearch: readError,
});

const reset = createRoute({getParentRoute: () => root, path: "/-/reset", component: ResetPage});

const workspace = createRoute({
    getParentRoute: () => root,
    path: "/$workspace",
    component: WorkspaceLayout,
    validateSearch: readAddress,
});

/** Pages that differ by environment offer a choice of it. */
const staticData = {environments: true} as const;

/** Pages that stand beside the tree of groups and applications. */
const TREE_DATA = {environments: true, tree: true} as const;

/** Pages that stand beside the navigation of the settings. */
const SETTINGS_DATA = {settings: true} as const;

const getParentRoute = () => workspace;

const pages = [
    createRoute({getParentRoute, path: "/", component: OverviewPage, staticData}),
    createRoute({getParentRoute, path: "/applications", component: ApplicationsPage, staticData: TREE_DATA}),
    createRoute({getParentRoute, path: "/scopes/$scopeId/$view", component: ScopePage, staticData: TREE_DATA}),
    createRoute({getParentRoute, path: "/changes", component: ChangesPage}),
    createRoute({getParentRoute, path: "/drafts/$draftId", component: DraftPage}),
    createRoute({getParentRoute, path: "/proposals/$proposalId", component: ProposalPage}),
    createRoute({getParentRoute, path: "/revisions/$number", component: RevisionPage}),
    createRoute({getParentRoute, path: "/loop", component: LoopPage, staticData}),
    createRoute({getParentRoute, path: "/loop/$view", component: LoopPage, staticData}),
    createRoute({getParentRoute, path: "/loop/changes/$changeId", component: ChangePage}),
    createRoute({getParentRoute, path: "/policies/$policyId", component: EditorPage, staticData: SETTINGS_DATA}),
    createRoute({getParentRoute, path: "/deployments", component: DeploymentsPage, staticData}),
    createRoute({getParentRoute, path: "/deployments/$deploymentId", component: DeploymentPage}),
    createRoute({getParentRoute, path: "/workflows", component: WorkflowsPage, staticData}),
    createRoute({getParentRoute, path: "/workflows/$workflowId", component: WorkflowPage}),
    createRoute({getParentRoute, path: "/workflow-runs/$runId", component: WorkflowRunPage}),
    createRoute({getParentRoute, path: "/operations/$operationId", component: OperationPage}),
    createRoute({getParentRoute, path: "/releases/$releaseId", component: ReleasePage}),
    createRoute({getParentRoute, path: "/instances", component: InstancesPage, staticData}),
    createRoute({getParentRoute, path: "/monitoring", component: MonitoringPage, staticData}),
    createRoute({getParentRoute, path: "/instances/new", component: CreatePage}),
    createRoute({getParentRoute, path: "/instances/$instanceId", component: InstancePage}),
    createRoute({getParentRoute, path: "/instances/$instanceId/$view", component: InstancePage}),
    createRoute({getParentRoute, path: "/instances/$instanceId/$view/$section", component: InstancePage}),
    createRoute({getParentRoute, path: "/bulk-operations", component: BulksPage}),
    createRoute({getParentRoute, path: "/bulk-operations/$bulkId", component: BulkPage}),
    createRoute({getParentRoute, path: "/retained-data", component: RetainedPage, staticData}),
    createRoute({getParentRoute, path: "/agents", component: AgentsPage}),
    createRoute({getParentRoute, path: "/agents/$agentId", component: AgentPage}),
    createRoute({getParentRoute, path: "/secrets", component: SecretsPage, staticData}),
    createRoute({getParentRoute, path: "/datastores", component: DatastoresPage}),
    createRoute({getParentRoute, path: "/assets", component: AssetsPage}),
    createRoute({getParentRoute, path: "/backups", component: BackupsPage}),
    createRoute({getParentRoute, path: "/transfers", component: TransfersPage}),
    createRoute({getParentRoute, path: "/panels", component: PanelsPage, staticData: SETTINGS_DATA}),
    createRoute({getParentRoute, path: "/panels/$importId", component: PanelImportPage, staticData: SETTINGS_DATA}),
    createRoute({
        getParentRoute,
        path: "/mirror-recoveries/$recoveryId",
        component: RecoveryPage,
        staticData: SETTINGS_DATA,
    }),
    createRoute({getParentRoute, path: "/templates", component: ListPage}),
    createRoute({getParentRoute, path: "/templates/new", component: EditPage}),
    createRoute({getParentRoute, path: "/templates/import", component: ImportPage}),
    createRoute({getParentRoute, path: "/templates/$templateId", component: TemplatePage}),
    createRoute({getParentRoute, path: "/templates/$templateId/$view", component: TemplatePage}),
    createRoute({getParentRoute, path: "/templates/$templateId/new", component: EditPage}),
    createRoute({getParentRoute, path: "/templates/$templateId/import", component: ImportPage}),
    createRoute({getParentRoute, path: "/templates/$templateId/apply", component: ApplyPage}),
    createRoute({getParentRoute, path: "/activity", component: ActivityPage}),
    createRoute({getParentRoute, path: "/activity/$view", component: ActivityPage}),
    createRoute({getParentRoute, path: "/access", component: AccessPage, staticData: SETTINGS_DATA}),
    createRoute({getParentRoute, path: "/access/$view", component: AccessPage, staticData: SETTINGS_DATA}),
    createRoute({getParentRoute, path: "/extensions", component: PluginManagementPage, staticData: SETTINGS_DATA}),
    createRoute({
        getParentRoute,
        path: "/extensions/$activationId",
        component: ActivationDetailPage,
        staticData: SETTINGS_DATA,
    }),
    createRoute({getParentRoute, path: "/plugin-pages/$activationId/$pointId", component: PluginPageRoute}),
    createRoute({getParentRoute, path: "/settings", component: SettingsPage, staticData: SETTINGS_DATA}),
    createRoute({getParentRoute, path: "/settings/$section", component: SettingsPage, staticData: SETTINGS_DATA}),
    createRoute({getParentRoute, path: "/updates/$runId", component: RunPage, staticData: SETTINGS_DATA}),
] as const;

export const router = createRouter({
    routeTree: root.addChildren([welcome, setup, entrance, account, reset, workspace.addChildren(pages)]),
    defaultErrorComponent: Crash,
    defaultStructuralSharing: true,
});

declare module "@tanstack/react-router" {
    interface Register {
        router: typeof router;
    }

    interface StaticDataRouteOption {
        readonly environments?: boolean;
        readonly settings?: boolean;
        readonly tree?: boolean;
    }
}
