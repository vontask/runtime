import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {releasesQuery, targetsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";

import {DeployDialog} from "./deploy-dialog";
import {ReleaseName} from "./release-name";

/** Releases never change, so this list is also the list of places to roll back to. */
export function ReleasesView({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, environment, can, findEnvironment} = useWorkspace();
    const {scope} = node;
    const releases = useInfiniteQuery(releasesQuery(id, {applicationId: scope.id, environmentId: environment?.id}));
    const targets = useQuery(targetsQuery(id, {applicationId: scope.id}));
    const [chosen, setChosenRelease] = useState<Schema<"Release">>();
    const active = new Set((targets.data ?? []).map(target => target.activeReleaseId));
    const items: readonly Schema<"Release">[] = releases.data?.pages.flatMap(page => page.items) ?? [];
    const destination = findEnvironment(chosen?.environmentId);

    if (releases.error !== null) {
        return <Failure error={releases.error} subject="releases" retry={releases.refetch} />;
    }

    if (releases.isPending) {
        return <Pending />;
    }

    if (items.length === 0) {
        return (
            <Empty title={environment === undefined ? "No releases yet" : `No releases for ${environment.name}`}>
                A release fixes one application&apos;s configuration for one environment. Deploying the latest
                configuration creates one.
            </Empty>
        );
    }

    return (
        <>
            <Ledger
                label="Releases"
                columns={["Release", ...(environment === undefined ? ["Environment"] : []), "Files", "Created", ""]}
            >
                {items.map(release => (
                    <tr key={release.id}>
                        <Cell>
                            <span className="font-semibold"><ReleaseName releaseId={release.id} /></span>
                            {active.has(release.id) && <span className="ml-2 text-note text-ink-soft">Active</span>}
                        </Cell>
                        {environment === undefined && (
                            <Cell label="Environment">{findEnvironment(release.environmentId)?.name}</Cell>
                        )}
                        <Cell label="Files">{release.fileCount}</Cell>
                        <Cell label="Created">
                            <Moment at={release.createdAt} /> <span className="text-ink-mute">by {release.author.name}</span>
                        </Cell>
                        <Cell>
                            {!active.has(release.id)
                                && can("deployment.create", {scopeId: scope.id, environmentId: release.environmentId})
                                && <Button small onClick={() => setChosenRelease(release)}>Deploy</Button>}
                        </Cell>
                    </tr>
                ))}
            </Ledger>
            <More query={releases} />
            {chosen !== undefined && destination !== undefined && (
                <DeployDialog
                    node={node}
                    environment={destination}
                    releaseId={chosen.id}
                    onClose={() => setChosenRelease(undefined)}
                />
            )}
        </>
    );
}
