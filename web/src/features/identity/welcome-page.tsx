import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Navigate, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {signOut} from "@/api/client";
import {principalQuery} from "@/api/queries";
import {readPreference} from "@/app/preference";
import {useBranding} from "@/features/branding/branding";
import {WorkspaceDialog} from "@/features/settings/workspace-dialog";
import {Button} from "@/ui/button";
import {Failure} from "@/ui/notice";

import {Frame} from "./frame";

/** Opens the last workspace this browser used. Only someone who belongs to none stays here. */
export function WelcomePage(): ReactElement | null {
    const {data, error, refetch} = useQuery(principalQuery);
    const {applicationName} = useBranding();
    const [creating, setCreatorOpen] = useState(false);
    const client = useQueryClient();
    const navigate = useNavigate();

    const departure = useMutation({
        mutationFn: signOut,
        onSettled: async address => {
            if (address !== undefined) {
                location.assign(address);

                return;
            }

            await navigate({to: "/sign-in"});

            client.clear();
        },
    });

    if (error !== null) {
        return <Frame title={applicationName}><Failure error={error} subject="your account" retry={refetch} /></Frame>;
    }

    if (data === undefined) {
        return null;
    }

    const recent: string | undefined = readPreference("workspace");
    const access = data.workspaces.find(workspace => workspace.slug === recent) ?? data.workspaces[0];

    if (access !== undefined) {
        return <Navigate to="/$workspace" params={{workspace: access.slug}} search={{}} replace />;
    }

    const administrator: boolean = data.user?.administrator === true;

    return (
        <Frame
            title={administrator ? "Create your first workspace" : "No workspace yet"}
            summary={administrator
                ? "A workspace holds your applications, their environments, and the people who look after them."
                : `You are signed in as ${data.name}, but you are not in a workspace. Ask an administrator to add you.`}
        >
            <div className="flex gap-2">
                {administrator && (
                    <Button tone="primary" icon="add" onClick={() => setCreatorOpen(true)}>New workspace</Button>
                )}
                <Button tone="quiet" busy={departure.isPending} onClick={() => departure.mutate()}>Sign out</Button>
            </div>
            {creating && <WorkspaceDialog onClose={() => setCreatorOpen(false)} />}
        </Frame>
    );
}
