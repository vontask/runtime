import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {principalQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Input} from "@/ui/field";
import {Refusal} from "@/ui/notice";
import {SettingRow, SettingsSection} from "@/ui/settings-layout";
import {useToast} from "@/ui/toast";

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
            className="grid max-w-[56rem] gap-4"
            onSubmit={event => {
                event.preventDefault();

                mutation.mutate();
            }}
        >
            <SettingsSection title="Workspace">
                <SettingRow label={<label htmlFor="workspace-name">Name</label>}>
                    <Input
                        id="workspace-name"
                        className="w-72 max-w-full"
                        maxLength={100}
                        value={name}
                        onChange={event => setWorkspaceName(event.target.value)}
                    />
                </SettingRow>
                <SettingRow
                    label={<label htmlFor="workspace-slug">Slug</label>}
                    note="Used in addresses. Changing it breaks links people have saved."
                >
                    <Input
                        id="workspace-slug"
                        code
                        className="w-72 max-w-full"
                        maxLength={63}
                        value={slug}
                        onChange={event => setWorkspaceSlug(event.target.value.toLowerCase())}
                    />
                </SettingRow>
            </SettingsSection>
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
