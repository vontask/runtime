import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import {groupQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Callout} from "@/ui/notice";

import {countNoun} from "./group-text";

/** The parts of a group's page that list its members. */
export type MemberPart = "home" | "included";

interface LinkProps {
    readonly scopeId: string;
    readonly part: MemberPart;
    readonly children: ReactNode;
}

function PartLink({scopeId, part, children}: LinkProps): ReactElement {
    const {slug} = useWorkspace();

    return (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId, view: "state"}}
            search={previous => ({env: previous.env})}
            hash={part}
            className="font-medium text-ink underline decoration-edge underline-offset-3 hover:decoration-ink"
        >
            {children}
        </Link>
    );
}

/** Says how far a setting on a group reaches, before anybody writes one that does not reach what they meant. */
export function ReachNote({node}: {readonly node: ScopeNode}): ReactElement | null {
    const {id} = useWorkspace();
    const {id: scopeId, kind, name} = node.scope;
    const {data} = useQuery({...groupQuery(id, scopeId), enabled: kind === "group"});

    if (kind !== "group" || data === undefined) {
        return null;
    }

    const {homeApplications: home, includedApplications: included} = data;

    if (home === 0) {
        return (
            <Callout tone="warning">
                <span className="font-semibold">Settings here currently reach nothing,</span> because no application
                belongs to {name}.
                {included > 0 && (
                    <>
                        {" "}
                        <PartLink scopeId={scopeId} part="included">
                            {countNoun(included, "included application")}
                        </PartLink>
                        {" "}
                        {included === 1 ? "keeps its own settings." : "keep their own settings."}
                    </>
                )}
            </Callout>
        );
    }

    if (included === 0) {
        return null;
    }

    return (
        <Callout>
            Applies to{" "}
            <PartLink scopeId={scopeId} part="home">
                {home === 1 ? "the application that belongs here" : `the ${home} applications that belong here`}
            </PartLink>
            .{" "}
            <PartLink scopeId={scopeId} part="included">
                {included === 1 ? "The one that is only included" : `The ${included} that are only included`}
            </PartLink>
            {included === 1 ? " keeps its own settings." : " keep their own settings."}
        </Callout>
    );
}
