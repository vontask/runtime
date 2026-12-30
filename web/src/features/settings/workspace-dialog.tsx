import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {principalQuery} from "@/api/queries";
import {Dialog, Form} from "@/ui/dialog";
import {createSlug} from "@/ui/slug";

import {IdentityFields} from "./identity-fields";

export function WorkspaceDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const [name, setWorkspaceName] = useState("");
    const [slug, setWorkspaceSlug] = useState<string>();
    const address: string = slug ?? createSlug(name);
    const client = useQueryClient();
    const navigate = useNavigate();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces", {body: {name: name.trim(), slug: address}})),
        onSuccess: async workspace => {
            // The new workspace has to be among the caller's workspaces before its address resolves.
            await client.invalidateQueries({queryKey: principalQuery.queryKey});

            onClose();

            await navigate({to: "/$workspace", params: {workspace: workspace.slug}, search: {}});
        },
    });

    return (
        <Dialog
            open
            title="New workspace"
            summary="A workspace has its own applications, environments, agents, and members."
            onClose={onClose}
        >
            <Form
                action="Create workspace"
                busy={mutation.isPending}
                blocked={name.trim() === "" || address === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <IdentityFields name={name} slug={address} onName={setWorkspaceName} onSlug={setWorkspaceSlug} />
            </Form>
        </Dialog>
    );
}
