import {useNavigate} from "@tanstack/react-router";
import {Command} from "cmdk";
import {Dialog as Primitive} from "radix-ui";
import type {ReactElement, ReactNode} from "react";

import {useReturnFocus} from "@/ui/dialog";
import {Icon, type IconName} from "@/ui/icon";

import {AREAS} from "./areas";
import {THEMES, useTheme} from "./theme";
import {useEnvironment, useWorkspace} from "./workspace";

const LOOP_PAGES = [
    {view: "applications", label: "Applications watched by Loop"},
    {view: "files", label: "Unmanaged files"},
    {view: "searches", label: "Searches for unmanaged files"},
] as const;

interface EntryProps {
    readonly value: string;
    readonly icon: IconName;
    readonly note?: string;
    readonly children: ReactNode;
    readonly onSelect: () => void;
}

function Entry({value, icon, note, children, onSelect}: EntryProps): ReactElement {
    return (
        <Command.Item
            value={value}
            onSelect={onSelect}
            className="flex h-9 cursor-pointer items-center gap-2.5 rounded-sm px-2.5 data-[selected=true]:bg-hover pointer-coarse:h-11"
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
    const {slug, tree, environments, environment, principal, holds} = useWorkspace();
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
        <Command loop label="Search">
            <div className="flex items-center gap-2.5 border-b border-rule px-4">
                <Icon name="search" className="text-ink-mute" />
                <Command.Input
                    placeholder="Go to an application, page, or environment"
                    className="h-12 min-w-0 flex-1 bg-transparent outline-none placeholder:text-ink-mute"
                />
                <kbd className="font-mono text-tiny text-ink-mute">Esc</kbd>
            </div>
            <Command.List className="max-h-[min(26rem,60dvh)] overflow-y-auto p-1.5">
                <Command.Empty className="px-2.5 py-6 text-ink-mute">Nothing matches.</Command.Empty>
                <Command.Group heading="Applications and groups" className={GROUP}>
                    {[...tree.nodes.values()].filter(node => node.scope.kind !== "root").map(({scope}) => (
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
                    {AREAS.filter(area => area.needs === undefined || holds(area.needs)).map(area => (
                        <Entry
                            key={area.to}
                            value={`page ${area.label}`}
                            icon={area.icon}
                            onSelect={run(() => navigate({
                                to: area.to,
                                params: {workspace: slug},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            {area.label}
                        </Entry>
                    ))}
                    {holds("config.read") && LOOP_PAGES.map(({view, label}) => (
                        <Entry
                            key={view}
                            value={`page loop ${label}`}
                            icon="loop"
                            note="Loop"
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
                            value="page add loop policy"
                            icon="loop"
                            note="Loop"
                            onSelect={run(() => navigate({
                                to: "/$workspace/policies/$policyId",
                                params: {workspace: slug, policyId: "new"},
                                search: previous => ({env: previous.env}),
                            }))}
                        >
                            Add Loop policy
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
