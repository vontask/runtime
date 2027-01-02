import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {assetsQuery, assetVersionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button, buttonClass} from "@/ui/button";
import {Digest} from "@/ui/copy";
import {DataTable, type Column} from "@/ui/data-table";
import {DetailPane, ListDetail} from "@/ui/detail-pane";
import {Dialog, Form} from "@/ui/dialog";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {AllowDialog} from "./allow-dialog";
import {AssetState, explainState} from "./asset-state";
import {UploadDialog} from "./upload-dialog";

type Asset = Schema<"Asset">;

export function AssetsPage(): ReactElement {
    const {id, holds} = useWorkspace();
    const {data, error, refetch} = useQuery(assetsQuery(id));
    const [uploading, setUploadOpen] = useState(false);
    const [opened, setOpenedId] = useState<string>();
    const [search, setSearch] = useState("");
    const assets: readonly Asset[] = data ?? [];
    const selected: Asset | undefined = assets.find(asset => asset.id === opened);

    const needle: string = search.trim().toLowerCase();

    const shown: readonly Asset[] = assets.filter(asset => [asset.name, asset.latest.label ?? ""]
        .some(text => text.toLowerCase().includes(needle)));

    const columns: readonly Column<Asset>[] = [
        {
            key: "name",
            label: "Name",
            sort: asset => asset.name,
            render: asset => (
                <button
                    type="button"
                    onClick={() => setOpenedId(asset.id)}
                    className="text-left font-medium break-all decoration-edge underline-offset-3 hover:underline"
                >
                    {asset.name}
                </button>
            ),
        },
        {key: "place", label: "Belongs to", render: asset => <ScopeLink scopeId={asset.scopeId} />},
        {
            key: "version",
            label: "Newest version",
            sort: asset => asset.latest.version,
            render: asset => (
                <>
                    v{asset.latest.version}
                    {asset.latest.label !== undefined && (
                        <span className="ml-2 text-ink-soft">{asset.latest.label}</span>
                    )}
                    <div><AssetState version={asset.latest} /></div>
                </>
            ),
        },
        {
            key: "size",
            label: "Size",
            numeric: true,
            sort: asset => asset.latest.size,
            render: asset => formatBytes(asset.latest.size),
        },
        {
            key: "uploaded",
            label: "Uploaded",
            above: "lg",
            sort: asset => asset.latest.createdAt,
            render: asset => <Moment at={asset.latest.createdAt} />,
        },
    ];

    const upload: ReactElement | false = holds("config.write") && (
        <Button tone="primary" icon="add" onClick={() => setUploadOpen(true)}>Upload asset</Button>
    );

    return (
        <Page
            fill
            title="Assets"
            actions={assets.length > 0 && upload}
        >
            <ListDetail
                name="assets"
                label="Asset details"
                detail={selected === undefined
                    ? undefined
                    : <AssetDetail key={selected.id} asset={selected} onClose={() => setOpenedId(undefined)} />}
                onClose={() => setOpenedId(undefined)}
            >
                {error !== null && <Failure error={error} subject="assets" retry={refetch} />}
                {data === undefined && error === null && <Pending />}
                {data !== undefined && assets.length === 0 && (
                    <Empty title="No assets" action={upload}>
                        Upload a file here, then add it at a path in a group's or application's configuration.
                    </Empty>
                )}
                {assets.length > 0 && (
                    <>
                        <Toolbar label="Find assets">
                            <SearchField label="Search assets" placeholder="Name" value={search} onChange={setSearch} />
                        </Toolbar>
                        {shown.length === 0
                            ? (
                                <Empty
                                    title="No assets match"
                                    action={<Button onClick={() => setSearch("")}>Clear filters</Button>}
                                />
                            )
                            : (
                                <DataTable
                                    label="Assets"
                                    rows={shown}
                                    columns={columns}
                                    identify={asset => asset.id}
                                    describe={asset => asset.name}
                                    order="name"
                                    menu={asset => (
                                        <Item icon="right" onSelect={() => setOpenedId(asset.id)}>Show versions</Item>
                                    )}
                                />
                            )}
                    </>
                )}
            </ListDetail>
            {uploading && <UploadDialog onClose={() => setUploadOpen(false)} />}
        </Page>
    );
}

interface RowProps {
    readonly name: string;
    readonly item: Schema<"AssetVersion">;
    readonly onReview: () => void;
}

function VersionRow({name, item, onReview}: RowProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {assetId, version, label, digest, size, available, author, createdAt, sourceInstanceId} = item;

    return (
        <li className="flex items-center gap-3 border-b border-rule py-2">
            <div className="min-w-0 flex-1">
                <p>
                    <span className="font-mono text-code font-semibold">v{version}</span>
                    {label !== undefined && <span className="ml-2">{label}</span>}
                    <span className="ml-2 text-ink-soft">{formatBytes(size)}</span>
                </p>
                <p className="text-ink-soft"><Moment at={createdAt} /> by {author.name}</p>
                {sourceInstanceId !== undefined && (
                    <p className="text-ink-soft">
                        {"Live file of "}
                        <Link
                            to="/$workspace/instances/$instanceId"
                            params={{workspace: slug, instanceId: sourceInstanceId}}
                            className="underline"
                        >
                            this instance
                        </Link>
                    </p>
                )}
                <div><AssetState version={item} /></div>
                <Digest value={digest} />
            </div>
            {available && item.examination === "held" && (
                <Button small aria-label={`Review credentials in v${version}`} onClick={onReview}>Review</Button>
            )}
            {available
                ? (
                    <a
                        href={`/api/v1/workspaces/${id}/assets/${assetId}/versions/${version}/content`}
                        download={name}
                        aria-label={`Download v${version}`}
                        className={buttonClass("quiet", true)}
                    >
                        Download
                    </a>
                )
                : <span className="max-w-48 text-note text-ink-mute">{explainState(item)}</span>}
        </li>
    );
}

interface DialogProps {
    readonly asset: Asset;
    readonly onClose: () => void;
}

function AssetDetail({asset, onClose}: DialogProps): ReactElement {
    const {id, can} = useWorkspace();
    const {name, scopeId} = asset;
    const versions = useQuery(assetVersionsQuery(id, asset.id));
    const [step, setDialogStep] = useState<"versions" | "upload" | "archive">("versions");
    const [reviewed, setReviewedVersion] = useState<Schema<"AssetVersion">>();
    const client = useQueryClient();
    const announce = useToast();

    const archival = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/assets/{assetId}", {
            params: {path: {workspaceId: id, assetId: asset.id}},
        })),
        onSuccess: async () => {
            announce(`${name} archived`);

            onClose();

            await client.invalidateQueries({queryKey: [id, "asset"]});
        },
    });

    return (
        <DetailPane
            title={name}
            summary={<>Belongs to <ScopeLink scopeId={scopeId} /></>}
            footer={can("config.write", {scopeId}) && (
                <>
                    <Button tone="quiet" onClick={() => setDialogStep("archive")}>Archive</Button>
                    <Button tone="primary" icon="add" onClick={() => setDialogStep("upload")}>New version</Button>
                </>
            )}
            onClose={onClose}
        >
            {versions.error !== null && <Failure error={versions.error} subject="versions" retry={versions.refetch} />}
            {versions.isPending && <Pending rows={2} />}
            <ul className="border-t border-edge">
                {versions.data?.map(item => (
                    <VersionRow key={item.version} name={name} item={item} onReview={() => setReviewedVersion(item)} />
                ))}
            </ul>
            {reviewed !== undefined && (
                <AllowDialog asset={asset} version={reviewed} onClose={() => setReviewedVersion(undefined)} />
            )}
            {step === "upload" && <UploadDialog asset={asset} onClose={() => setDialogStep("versions")} />}
            <Dialog open={step === "archive"} title={`Archive ${name}?`} onClose={() => setDialogStep("versions")}>
                <Form
                    action="Archive asset"
                    tone="danger"
                    busy={archival.isPending}
                    error={archival.error}
                    onSubmit={() => archival.mutate()}
                    onCancel={() => setDialogStep("versions")}
                >
                    <p className="text-ink-soft">
                        Configuration and releases that use it keep working, and its name becomes free. Versions that
                        nothing uses are deleted after the workspace's grace period. This cannot be undone.
                    </p>
                </Form>
            </Dialog>
        </DetailPane>
    );
}
