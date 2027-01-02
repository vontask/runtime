import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import type {PlaceValue} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {Item, Menu} from "@/ui/menu";

import type {EditorKind} from "./editor-page";
import {PolicyDialog} from "./policy-dialog";

interface AddProps {
    /** Where the policy starts out. */
    readonly place?: PlaceValue;
    readonly primary?: boolean;
}

/** Offers the kinds of policies. Those with many settings open a page, and the others a dialog. */
export function AddPolicy({place, primary = false}: AddProps): ReactElement {
    const {slug} = useWorkspace();
    const [creating, setCreatorKind] = useState<Schema<"PolicyKind">>();
    const navigate = useNavigate();

    function open(kind: EditorKind): void {
        void navigate({
            to: "/$workspace/policies/$policyId",
            params: {workspace: slug, policyId: "new"},
            search: previous => ({
                env: previous.env,
                ...(place === undefined ? {} : {scope: place.scopeId}),
                ...(kind === "detection" ? {show: kind} : {}),
            }),
        });
    }

    return (
        <>
            <Menu
                trigger={<Button tone={primary ? "primary" : "plain"} icon="add">Add policy</Button>}
            >
                <Item note="Publishing, deploying, or administration" onSelect={() => setCreatorKind("publication")}>
                    Approval
                </Item>
                <Item note="How changes on running instances are handled" onSelect={() => open("loop")}>Live changes</Item>
                <Item note="What counts as a credential" onSelect={() => open("detection")}>Detection</Item>
                <Item note="Live files that only some people may open" onSelect={() => setCreatorKind("protected")}>
                    Protected path
                </Item>
            </Menu>
            {creating !== undefined && (
                <PolicyDialog
                    policy={undefined}
                    type={creating}
                    {...(place === undefined ? {} : {initial: place})}
                    onClose={() => setCreatorKind(undefined)}
                />
            )}
        </>
    );
}
