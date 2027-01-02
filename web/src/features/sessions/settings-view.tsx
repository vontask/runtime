import {useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {writeSize} from "@/features/configuration/workload-values";
import {HoldSection} from "@/features/fleet/holds";
import {useInstanceRights, type InstanceRights} from "@/features/fleet/instance-actions";
import {HooksDialog} from "@/features/hooks/hooks-dialog";
import {Button} from "@/ui/button";
import {Cell, Ledger} from "@/ui/ledger";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {SettingsLayout} from "@/ui/settings-layout";

import {HookList} from "./hook-list";
import {IdentitySection} from "./identity-section";
import {MigrationSection} from "./migration-section";
import {useTerms, type SessionTerms} from "./session-access";

type Instance = Schema<"Instance">;

interface PartProps {
    readonly instance: Instance;
    readonly terms: SessionTerms;
    readonly rights: InstanceRights;
}

interface SettingsPart {
    readonly key: string;
    readonly label: string;
    readonly group: "Instance" | "Maintenance";
    /** Whether the page has anything to show for this instance and this reader. */
    readonly applies: (props: PartProps) => boolean;
    readonly render: (props: PartProps) => ReactElement;
}

const PARTS: readonly SettingsPart[] = [
    {
        key: "machine",
        label: "Machine",
        group: "Instance",
        applies: () => true,
        render: ({instance}) => <MigrationSection instance={instance} />,
    },
    {
        key: "ports",
        label: "Ports",
        group: "Instance",
        applies: ({instance, terms}) => instance.observed.ports.length > 0 || (terms.workload?.ports ?? []).length > 0,
        render: PortSection,
    },
    {
        key: "volumes",
        label: "Volumes",
        group: "Instance",
        applies: () => true,
        render: VolumeSection,
    },
    {
        key: "identity",
        label: "Server UUID",
        group: "Instance",
        applies: () => true,
        render: ({instance}) => <IdentitySection instance={instance} />,
    },
    {
        key: "holds",
        label: "Holds",
        group: "Maintenance",
        applies: ({instance, rights}) => rights.power || (instance.holds ?? []).length > 0,
        render: ({instance}) => <HoldSection instance={instance} />,
    },
    {
        key: "hooks",
        label: "Hooks",
        group: "Maintenance",
        applies: ({instance, rights}) => rights.power || (instance.observed.pendingHooks ?? []).length > 0,
        render: HookSection,
    },
];

const GROUPS = ["Instance", "Maintenance"] as const;

/** What is set or done rarely, on pages of its own. An unknown address shows the first page. */
export function SettingsView({instance}: {readonly instance: Instance}): ReactElement {
    const {slug} = useWorkspace();
    const {section} = useParams({strict: false});
    const terms: SessionTerms = useTerms(instance);
    const rights: InstanceRights = useInstanceRights()(instance);
    const shown: readonly SettingsPart[] = PARTS.filter(part => part.applies({instance, terms, rights}));
    const current: SettingsPart | undefined = shown.find(part => part.key === section) ?? shown[0];

    return (
        <div className="-mx-4 -mt-4 flex-1 sm:-mx-6">
            <SettingsLayout
                label="Instance settings"
                groups={GROUPS.map(label => ({
                    label,
                    items: shown.filter(({group}) => group === label).map(part => ({
                        key: part.key,
                        label: part.label,
                        selected: part === current,
                        link: {
                            to: "/$workspace/instances/$instanceId/$view/$section",
                            params: {workspace: slug, instanceId: instance.id, view: "settings", section: part.key},
                        },
                    })),
                }))}
            >
                <div className="max-w-5xl px-4 py-4 sm:px-6">{current?.render({instance, terms, rights})}</div>
            </SettingsLayout>
        </div>
    );
}

function PortSection({instance: {observed}, terms: {workload}}: PartProps): ReactElement {
    const columns: readonly string[] = ["Name", "On the machine", "In the application"];

    const fixed: ReadonlySet<string> = new Set(
        (workload?.ports ?? []).filter(({host = 0}) => host > 0).map(({name}) => name),
    );

    return (
        <Section title="Ports" note="The configuration of the application decides which ports it opens.">
            {observed.ports.length === 0
                ? <p className="py-2 text-ink-mute">The machine reports no open ports for this instance.</p>
                : (
                    <Ledger label="Ports" columns={workload === undefined ? columns : [...columns, "Chosen by"]}>
                        {observed.ports.map(({name, container, host, address, protocol = "tcp"}) => (
                            <tr key={name}>
                                <Cell><span className="font-medium">{name}</span></Cell>
                                <Cell label="On the machine">
                                    {host === undefined
                                        ? <span className="text-ink-mute">Not published</span>
                                        : (
                                            <code className="font-mono text-code">
                                                {address === undefined ? host : `${address}:${host}`}
                                            </code>
                                        )}
                                </Cell>
                                <Cell label="In the application">{container}/{protocol}</Cell>
                                {workload !== undefined && (
                                    <Cell label="Chosen by">
                                        {fixed.has(name) ? "The configuration" : "The machine"}
                                    </Cell>
                                )}
                            </tr>
                        ))}
                    </Ledger>
                )}
        </Section>
    );
}

function VolumeSection({terms}: PartProps): ReactElement {
    const {workload, pending, error, retry, readable} = terms;
    const volumes: readonly Schema<"Volume">[] = workload?.volumes ?? [];

    return (
        <Section
            title="Volumes"
            note="Folders that deployments leave alone. They are kept when the instance is removed."
        >
            {pending && error === null && <Pending rows={1} label="Loading volumes" />}
            {error !== null && <Failure error={error} subject="the release of this instance" retry={retry} />}
            {!readable && (
                <p className="py-2 text-ink-mute">
                    The release describes the volumes, and your roles do not allow you to read it. A workspace
                    administrator can give you access.
                </p>
            )}
            {volumes.length > 0 && (
                <Ledger label="Volumes" columns={["Name", "Path in the application", "Size limit"]}>
                    {volumes.map(({name, mount, sizeBytes = 0}) => (
                        <tr key={name}>
                            <Cell><span className="font-medium break-all">{name}</span></Cell>
                            <Cell label="Path in the application"><span className="break-all">{mount}</span></Cell>
                            <Cell label="Size limit">
                                {sizeBytes > 0 ? writeSize(sizeBytes) : <span className="text-ink-mute">None</span>}
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            {workload !== undefined && volumes.length === 0 && (
                <p className="py-2 text-ink-mute">
                    This instance has no volumes. Its files are deleted some time after it is removed.
                </p>
            )}
        </Section>
    );
}

function HookSection({instance, rights}: PartProps): ReactElement {
    const [visible, setDialogVisible] = useState(false);
    const {pendingHooks = []} = instance.observed;

    return (
        <Section
            title="Hooks"
            note="Hooks tell the application about changed files, so that it need not restart. They are part of its
                configuration."
            actions={rights.power && instance.desired.running && (
                <Button small icon="run-hooks" onClick={() => setDialogVisible(true)}>Run hooks</Button>
            )}
        >
            {pendingHooks.length === 0
                ? <p className="py-2 text-ink-mute">No hook is waiting to run.</p>
                : <HookList hooks={pendingHooks} />}
            {visible && <HooksDialog instance={instance} onClose={() => setDialogVisible(false)} />}
        </Section>
    );
}
