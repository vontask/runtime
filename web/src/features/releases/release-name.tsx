import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {releaseQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";

interface NameProps {
    readonly releaseId: string | undefined;
}

/** A release is recognised by the revision it resolved and the start of its digest. */
export function ReleaseName({releaseId}: NameProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {data} = useQuery({...releaseQuery(id, releaseId ?? ""), enabled: releaseId !== undefined});

    if (releaseId === undefined) {
        return <span className="text-ink-mute">None</span>;
    }

    return (
        <Link
            to="/$workspace/releases/$releaseId"
            params={{workspace: slug, releaseId}}
            search={previous => ({env: previous.env})}
            className="whitespace-nowrap decoration-edge underline-offset-3 hover:underline"
        >
            {data === undefined
                ? releaseId.slice(0, 8)
                : <>Revision {data.revision}<span className="ml-1.5 font-mono text-note text-ink-mute">{data.digest.slice(0, 7)}</span></>}
        </Link>
    );
}
