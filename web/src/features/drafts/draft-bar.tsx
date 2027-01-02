import {Link, useLocation} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {buttonClass} from "@/ui/button";
import {Icon} from "@/ui/icon";

import {useDraft} from "./working-draft";

/** Follows the user while a draft is open, because unpublished edits change what configuration pages show. */
export function DraftBar(): ReactElement | null {
    const {slug} = useWorkspace();
    const {draft, changes} = useDraft();
    const {pathname} = useLocation();

    if (draft === undefined || changes.length === 0 || pathname.includes(`/drafts/${draft.id}`)) {
        return null;
    }

    return (
        <aside
            aria-label="Working draft"
            className="flex shrink-0 items-center gap-3 border-t border-rule bg-here-wash px-4 py-2 sm:px-8 md:border-l"
        >
            <Icon name="draft" className="text-here" />
            {/* The title gives way first, so the number of changes stays readable on a phone. */}
            <p className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2">
                <span className="max-w-full truncate font-semibold">{draft.title}</span>
                <span className="shrink-0 text-ink-soft">
                    {changes.length === 1 ? "1 change" : `${changes.length} changes`}
                    <span className="max-sm:sr-only"> not published</span>
                </span>
            </p>
            <Link
                to="/$workspace/drafts/$draftId"
                params={{workspace: slug, draftId: draft.id}}
                search={previous => ({env: previous.env})}
                className={buttonClass("primary", true)}
            >
                Review
            </Link>
        </aside>
    );
}
