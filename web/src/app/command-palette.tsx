import {useQuery} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {Command} from "cmdk";
import {Dialog as Primitive} from "radix-ui";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {instancesQuery} from "@/api/queries";
import {mayCreate} from "@/features/fleet/create-page";
import {useReturnFocus} from "@/ui/dialog";
import {Icon, type IconName} from "@/ui/icon";

import {listAreas} from "./areas";
import {listSettings} from "./settings-map";
import {THEMES, useTheme} from "./theme";
import {useEnvironment, useWorkspace} from "./workspace";

const LOOP_PAGES = [
    {view: "applications", label: "Applications watched for live changes"},
    {view: "files", label: "Files outside the configuration"},
    {view: "searches", label: "Searches for files outside the configuration"},
] as const;

const INSTANCE_PAGES = [
    {view: "overview", label: undefined, icon: "instance"},
    {view: "console", label: "Console", icon: "console"},
    {view: "files", label: "Files", icon: "folder"},
] as const;

/** Before anything is typed, a few names show what can be found without hiding the pages below them. */
const SAMPLE = 6;

interface EntryProps {
    readonly value: string;
    readonly icon: IconName;
    readonly note?: string;
    readonly children: ReactNode;
    readonly onSelect: () => void;
}

/** Identifies an entry, and holds the words that find it. */
function nameEntry({id, name}: Schema<"Instance">, page = ""): string {
    return `${name} ${page} ${id}`;
}

function Entry({value, icon, note, children, onSelect}: EntryProps): ReactElement {
    return (
        <Command.Item
            value={value}
            onSelect={onSelect}
            className="flex h-8 cursor-default items-center gap-2.5 rounded-sm px-2.5 data-[selected=true]:bg-hover pointer-coarse:h-11"
        >
            <Icon name={icon} className="text-ink-mute" />
            <span className="min-w-0 truncate">{children}</span>
            {note !== undefined && <span className="ml-auto shrink-0 pl-3 text-note text-ink-mute">{note}</span>}
        </Command.Item>
    );
}

interface PaletteProps {
    readonly open: boolean;
    readonly onChange: (open: boolean) => void;
}

const GROUP = "[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:pt-2.5 [&_[cmdk-group-heading]]:pb-1 "
    + "[&_[cmdk-group-heading]]:text-note [&_[cmdk-group-heading]]:text-ink-mute";

export function CommandPalette({open, onChange}: PaletteProps): ReactElement {
    const returnFocus = useReturnFocus(open);

    return (
        <Primitive.Root open={open} onOpenChange={onChange}>
            <Primitive.Portal>
                <Primitive.Overlay className="fixed inset-0 z-40 bg-veil" />
                <Primitive.Content
                    aria-describedby={undefined}
                    onCloseAutoFocus={returnFocus}
                    className="fixed inset-x-2 top-2 z-50 overflow-hidden rounded-md bg-raised shadow-float data-[state=open]:animate-rise sm:inset-x-auto sm:top-[14dvh] sm:left-1/2 sm:w-[min(38rem,94vw)] sm:-translate-x-1/2"
                >
                    <Primitive.Title className="sr-only">Search</Primitive.Title>
                    <PaletteBody close={() => onChange(false)} />
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}

function PaletteBody({close}: {readonly close: () => void}): ReactElement {
    const workspace = useWorkspace();
    const {id, slug, tree, environments, environment, principal, holds, findScope} = workspace;
    const [text, setSearchText] = useState("");
    const [current, setCurrentEntry] = useState("");
    const [moved, setMoved] = useState(false);
    const instances = useQuery({...instancesQuery(id), enabled: holds("instance.read")});
    const searching: boolean = text.trim() !== "";
    const [first] = instances.data ?? [];

    // The list would otherwise keep what was first before the instances arrived, and start half way down.
    const marked: string = searching || moved || first === undefined ? current : nameEntry(first);
    const scopes = [...tree.nodes.values()].filter(node => node.scope.kind !== "root");
    const selectEnvironment = useEnvironment();
    const [, setThemeChoice] = useTheme();
    const navigate = useNavigate();

    function run(action: () => unknown): () => void {
        return () => {
            close();

            void action();
        };
    }

    return (
        <Command
            loop
            label="Search"
            value={marked}
            onValueChange={setCurrentEntry}
            onPointerMove={() => setMoved(true)}
            onKeyDown={() => setMoved(true)}
        >
            <div className="flex items-center gap-2.5 border-b border-rule px-4">
                <Icon name="search" className="text-ink-mute" />
                <Command.Input
                    value={text}
                    onValueChange={setSearchText}
                    placeholder="Go to an instance, application, or page"
                    className="h-11 min-w-0 flex-1 bg-transparent outline-none placeholder:text-ink-mute"
                />
                <kbd className="font-sans text-tiny text-ink-mute">Esc</kbd>
            </div>
            <Command.List className="max-h-[min(26rem,60dvh)] overflow-y-auto p-1.5">
                <Command.Empty className="px-2.5 py-6 text-ink-mute">Nothing matches.</Command.Empty>
                {mayCreate({holds}) && (
                    <Command.Group heading="Actions" className={GROUP}>
                        <Entry
                            value="new instance add create server"
                            icon="add"
                            onSelect={run(() => navigate({
                                to: "/$workspace/instances/new",
                                params: {workspace: slug},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            New instance
                        </Entry>
                    </Command.Group>
                )}
                {(instances.data?.length ?? 0) > 0 && (
                    <Command.Group heading="Instances" className={GROUP}>
                        {(searching ? instances.data : instances.data?.slice(0, SAMPLE))?.flatMap(instance =>
                            (searching ? INSTANCE_PAGES : INSTANCE_PAGES.slice(0, 1)).map(({view, label, icon}) => (
                                <Entry
                                    key={`${instance.id} ${view}`}
                                    value={nameEntry(instance, label)}
                                    icon={icon}
                                    note={findScope(instance.applicationId)?.scope.name ?? ""}
                                    onSelect={run(() => navigate({
                                        to: "/$workspace/instances/$instanceId/$view",
                                        params: {workspace: slug, instanceId: instance.id, view},
                                        search: previous => ({env: previous.env}),
                                    }))}
                                >
                                    {label === undefined ? instance.name : `${instance.name}: ${label}`}
                                </Entry>
                            )))}
                    </Command.Group>
                )}
                <Command.Group heading="Applications and groups" className={GROUP}>
                    {(searching ? scopes : scopes.slice(0, SAMPLE)).map(({scope}) => (
                        <Entry
                            key={scope.id}
                            value={`${scope.name} ${scope.path} ${scope.id}`}
                            icon={scope.kind === "group" ? "group" : "application"}
                            note={scope.path}
                            onSelect={run(() => navigate({
                                to: "/$workspace/scopes/$scopeId/$view",
                                params: {workspace: slug, scopeId: scope.id, view: "state"},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            {scope.name}
                        </Entry>
                    ))}
                </Command.Group>
                <Command.Group heading="Environment" className={GROUP}>
                    <Entry
                        value="environment all environments"
                        icon="environment"
                        {...(environment === undefined ? {note: "Viewing"} : {})}
                        onSelect={run(() => selectEnvironment(undefined))}
                    >
                        All environments
                    </Entry>
                    {environments.map(item => (
                        <Entry
                            key={item.id}
                            value={`environment ${item.name} ${item.slug}`}
                            icon="environment"
                            {...(item === environment ? {note: "Viewing"} : {})}
                            onSelect={run(() => selectEnvironment(item))}
                        >
                            {item.name}
                        </Entry>
                    ))}
                </Command.Group>
                <Command.Group heading="Pages" className={GROUP}>
                    {listAreas(workspace).flatMap(({label: area, icon, sections}) => sections.map(section => (
                        <Entry
                            key={section.to}
                            value={`page ${area} ${section.label}`}
                            icon={icon}
                            {...(section.label === area ? {} : {note: area})}
                            onSelect={run(() => navigate({
                                to: section.to,
                                params: {workspace: slug},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            {section.label}
                        </Entry>
                    )))}
                    {listSettings(workspace).flatMap(({topics}) => topics).map(({key, label, to}) => (
                        <Entry
                            key={`settings ${key}`}
                            value={`settings ${label}`}
                            icon="settings"
                            note="Settings"
                            onSelect={run(() => navigate({
                                to: to ?? "/$workspace/settings/$section",
                                params: {workspace: slug, section: key},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            {label}
                        </Entry>
                    ))}
                    {holds("config.read") && LOOP_PAGES.map(({view, label}) => (
                        <Entry
                            key={view}
                            value={`page live changes ${label}`}
                            icon="loop"
                            note="Changes"
                            onSelect={run(() => navigate({
                                to: "/$workspace/loop/$view",
                                params: {workspace: slug, view},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            {label}
                        </Entry>
                    ))}
                    {holds("policy.manage") && (
                        <Entry
                            value="page add live change policy"
                            icon="loop"
                            note="Changes"
                            onSelect={run(() => navigate({
                                to: "/$workspace/policies/$policyId",
                                params: {workspace: slug, policyId: "new"},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            Add live change policy
                        </Entry>
                    )}
                </Command.Group>
                {principal.workspaces.length > 1 && (
                    <Command.Group heading="Workspaces" className={GROUP}>
                        {principal.workspaces.map(workspace => (
                            <Entry
                                key={workspace.workspaceId}
                                value={`workspace ${workspace.name}`}
                                icon="root"
                                onSelect={run(() => navigate({
                                    to: "/$workspace",
                                    params: {workspace: workspace.slug},
                                    search: {},
                                }))}
                            >
                                {workspace.name}
                            </Entry>
                        ))}
                    </Command.Group>
                )}
                <Command.Group heading="Theme" className={GROUP}>
                    {THEMES.map(({value, label}) => (
                        <Entry
                            key={value}
                            value={`theme ${label}`}
                            icon={value === "dark" ? "dark" : "light"}
                            onSelect={run(() => setThemeChoice(value))}
                        >
                            {label}
                        </Entry>
                    ))}
                </Command.Group>
            </Command.List>
        </Command>
    );
}
