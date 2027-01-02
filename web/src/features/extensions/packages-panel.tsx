import {useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Choice} from "@/ui/field";
import {Divider, Item} from "@/ui/menu";
import {Empty, Failure, Pending} from "@/ui/notice";
import {PageActions} from "@/ui/page";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {extensionPackagesQuery, packageQuery} from "./extension-queries";
import {clockTime, describeUse, formatBytes, kindLabel, trustLabel} from "./extensions-text";
import {InstallDialog} from "./install-dialog";
import {RemovalDialog, type Removal} from "./removal-dialog";

type Package = Schema<"ExtensionPackage">;
type Version = Schema<"ExtensionPackageVersion">;
type Kind = "all" | "theme" | "plugin";

interface Entry {
    readonly item: Package;
    readonly version: Version;
    readonly name: string;
    readonly uses: readonly Schema<"ExtensionVersionUse">[];
}

const KINDS = [
    {value: "all", label: "All"},
    {value: "theme", label: "Themes"},
    {value: "plugin", label: "Plugins"},
] as const;

function listEntries(items: readonly Package[]): readonly Entry[] {
    return items.flatMap(item => item.versions.map(version => ({
        item,
        version,
        name: version.manifest?.name ?? item.name,
        uses: (item.usedBy ?? []).filter(use => use.version === version.version),
    })));
}

function describeCompatibility({compatibility, manifest}: Version): string {
    if (compatibility === undefined) {
        return manifest?.runtime ?? "Unknown";
    }

    return compatibility.compatible ? "Compatible" : "Not compatible";
}

const COLUMNS: readonly Column<Entry>[] = [
    {
        key: "name",
        label: "Package",
        sort: entry => entry.name,
        render: ({item, name}) => (
            <span className="min-w-0">
                <span className="font-medium">{name}</span>
                <span className="ml-2 text-note text-ink-mute break-all">{item.id}</span>
            </span>
        ),
    },
    {
        key: "version",
        label: "Version",
        sort: ({version}) => version.version,
        render: ({version}) => (
            <span title={`${formatBytes(version.sizeBytes)}, ${String(version.fileCount)} files`}>
                {version.version}
                {version.state !== "installed" && <span className="ml-1.5 text-ink-mute">Removed</span>}
            </span>
        ),
    },
    {key: "kind", label: "Kind", above: "xl", sort: ({item}) => item.kind, render: ({item}) => kindLabel(item.kind)},
    {
        key: "signature",
        label: "Signature",
        render: ({version}) => <span title={version.signature.keyId}>{trustLabel(version.signature)}</span>,
    },
    {
        key: "compatibility",
        label: "This server",
        above: "lg",
        render: ({version}) => (
            <span title={`Needs Runtime ${version.manifest?.runtime ?? "range unknown"}`}>
                {describeCompatibility(version)}
            </span>
        ),
    },
    {
        key: "uses",
        label: "Used by",
        render: ({uses}) => uses.length === 0
            ? <span className="text-ink-mute">Not in use</span>
            : uses.map(describeUse).join(", "),
    },
    {
        key: "installed",
        label: "Installed",
        above: "xl",
        sort: ({version}) => version.createdAt,
        render: ({version}) => clockTime(version.createdAt),
    },
];

/** The installed packages, with installation from a file and the removal of single versions. */
export function PackagesPanel(): ReactElement {
    const packages = useQuery(extensionPackagesQuery);
    const client = useQueryClient();
    const [installing, setInstalling] = useState(false);
    const [removal, setRemoval] = useState<Removal | undefined>();
    const [search, setSearch] = useState("");
    const [kind, setKind] = useState<Kind>("all");

    async function openRemoval({item, version, uses}: Entry): Promise<void> {
        // The list may be old, so ask again what uses the package before offering to remove it.
        const detail: Package | undefined = await client.fetchQuery(packageQuery(item.id)).catch(() => undefined);

        setRemoval({
            packageId: item.id,
            version: version.version,
            uses: detail?.usedBy?.filter(use => use.version === undefined || use.version === version.version) ?? uses,
            dependants: detail?.dependants ?? item.dependants,
        });
    }

    function clearFilters(): void {
        setSearch("");
        setKind("all");
    }

    if (packages.data === undefined && packages.error !== null) {
        return <Failure error={packages.error} subject="the installed packages" retry={packages.refetch} />;
    }

    if (packages.data === undefined) {
        return <Pending rows={5} label="Loading packages" />;
    }

    const needle: string = search.trim().toLowerCase();
    const all: readonly Entry[] = listEntries(packages.data);

    const shown: readonly Entry[] = all.filter(({item, name}) => (kind === "all" || item.kind === kind)
        && `${name} ${item.id}`.toLowerCase().includes(needle));

    const install: ReactElement = (
        <Button tone="primary" icon="asset" onClick={() => setInstalling(true)}>Install package</Button>
    );

    return (
        <section aria-label="Installed packages">
            <h3 className="sr-only">Installed packages</h3>
            <PageActions>{all.length > 0 && install}</PageActions>
            {all.length === 0 && (
                <Empty title="No packages are installed" action={install}>
                    Install a theme to change how the dashboard looks, or a plugin to add pages and integrations.
                </Empty>
            )}
            {all.length > 0 && (
                <Toolbar label="Packages">
                    <SearchField label="Search packages" value={search} onChange={setSearch} />
                    <Choice label="Kind" value={kind} options={KINDS} onChange={setKind} />
                </Toolbar>
            )}
            {all.length > 0 && shown.length === 0 && (
                <Empty title="No package matches" action={<Button onClick={clearFilters}>Clear filters</Button>} />
            )}
            {shown.length > 0 && (
                <DataTable
                    label="Installed packages"
                    rows={shown}
                    columns={COLUMNS}
                    order="name"
                    identify={({version}) => version.versionId}
                    describe={({item, version}) => `${item.id} ${version.version}`}
                    menu={entry => (
                        <>
                            <Item icon="copy" onSelect={() => void navigator.clipboard.writeText(entry.item.id)}>
                                Copy package ID
                            </Item>
                            {entry.version.state === "installed" && (
                                <>
                                    <Divider />
                                    <Item danger icon="remove" onSelect={() => void openRemoval(entry)}>
                                        Remove version…
                                    </Item>
                                </>
                            )}
                        </>
                    )}
                />
            )}
            {installing && <InstallDialog onClose={() => setInstalling(false)} />}
            {removal !== undefined && <RemovalDialog removal={removal} onClose={() => setRemoval(undefined)} />}
        </section>
    );
}
