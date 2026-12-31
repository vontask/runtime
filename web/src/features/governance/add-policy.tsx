import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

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
    const [adding, setCreatorOpen] = useState(false);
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
                <Item note="Publishing, deploying, or administration" onSelect={() => setCreatorOpen(true)}>
                    Approval
                </Item>
                <Item note="How changes on running instances are handled" onSelect={() => open("loop")}>Loop</Item>
                <Item note="What counts as a credential" onSelect={() => open("detection")}>Detection</Item>
            </Menu>
            {adding && (
                <PolicyDialog
                    policy={undefined}
                    {...(place === undefined ? {} : {initial: place})}
                    onClose={() => setCreatorOpen(false)}
                />
            )}
        </>
    );
}
