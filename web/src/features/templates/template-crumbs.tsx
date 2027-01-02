import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";

/** What lies between the start of the breadcrumbs and a page about templates. */
export function useCrumbs(template: Schema<"Template"> | undefined): readonly ReactElement[] {
    const {slug} = useWorkspace();

    const list: ReactElement = (
        <Link
            to="/$workspace/templates"
            params={{workspace: slug}}
            search={previous => ({env: previous.env})}
            className="hover:text-ink hover:underline"
        >
            Templates
        </Link>
    );

    if (template === undefined) {
        return [list];
    }

    return [
        list,
        <Link
            to="/$workspace/templates/$templateId"
            params={{workspace: slug, templateId: template.id}}
            search={previous => ({env: previous.env})}
            className="hover:text-ink hover:underline"
        >
            {template.name}
        </Link>,
    ];
}
