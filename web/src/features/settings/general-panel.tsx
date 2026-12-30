import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {principalQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Refusal} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {IdentityFields} from "./identity-fields";

export function GeneralPanel(): ReactElement {
    const {id, ...current} = useWorkspace();
    const [name, setWorkspaceName] = useState(current.name);
    const [slug, setWorkspaceSlug] = useState(current.slug);
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();
    const changed: boolean = name.trim() !== current.name || slug !== current.slug;

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PATCH("/workspaces/{workspaceId}", {
            params: {path: {workspaceId: id}},
            body: {name: name.trim(), slug},
        })),
        onSuccess: async workspace => {
            await client.invalidateQueries({queryKey: principalQuery.queryKey});

            await navigate({
                to: "/$workspace/settings/$section",
                params: {workspace: workspace.slug, section: "workspace"},
                search: previous => ({env: previous.env}),
                replace: true,
            });

            announce("Workspace saved");
        },
    });

    return (
        <form
            className="grid max-w-md gap-4"
            onSubmit={event => {
                event.preventDefault();

                mutation.mutate();
            }}
        >
            <IdentityFields
                name={name}
                slug={slug}
                hint="Used in addresses. Changing it breaks links people have saved."
                onName={setWorkspaceName}
                onSlug={setWorkspaceSlug}
            />
            <Refusal error={mutation.error} />
            <div>
                <Button
                    type="submit"
                    tone="primary"
                    busy={mutation.isPending}
                    disabled={!changed || name.trim() === "" || slug === ""}
                >
                    Save
                </Button>
            </div>
        </form>
    );
}
