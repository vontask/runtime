import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {REASONS} from "@/features/hooks/hook-text";
import {Status} from "@/ui/status";

interface ListProps {
    readonly hooks: NonNullable<Schema<"Instance">["observed"]["pendingHooks"]>;
}

/** Hooks whose files are in place, while the application has not been told about them. */
export function HookList({hooks}: ListProps): ReactElement {
    return (
        <ul className="border-t border-rule">
            {hooks.map(({name, reason}) => (
                <li key={name} className="flex flex-wrap items-center gap-x-4 border-b border-rule py-2">
                    <span className="w-36"><Status tone={REASONS[reason].tone}>{REASONS[reason].label}</Status></span>
                    <span className="min-w-0 flex-1 font-medium break-all">{name}</span>
                </li>
            ))}
        </ul>
    );
}
