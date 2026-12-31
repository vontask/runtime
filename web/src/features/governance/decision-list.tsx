import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Icon, type IconName} from "@/ui/icon";
import {Moment} from "@/ui/moment";

import type {Lapse} from "./standing";

type Action = Schema<"DecisionAction">;

const ACTIONS: Readonly<Record<Action, readonly [IconName, string]>> = {
    submitted: ["draft", "submitted this"],
    approved: ["check", "approved"],
    rejected: ["close", "rejected this"],
    commented: ["right", "commented"],
    cancelled: ["close", "cancelled this"],
    published: ["revision", "carried this out"],
    overridden: ["warning", "overrode the requirements"],
};

const LAPSES: Readonly<Record<Lapse, string>> = {
    content: "No longer counts. The change itself is different now.",
    impact: "No longer counts. Something else changed what this would do.",
};

interface ListProps {
    /** Oldest first. */
    readonly decisions: readonly Schema<"Decision">[];
    readonly lapses: ReadonlyMap<string, Lapse>;
}

/** Everything that was said and decided. Nothing is ever removed from it, including approvals that stopped counting. */
export function DecisionList({decisions, lapses}: ListProps): ReactElement {
    return (
        <ol aria-label="History" className="border-t border-edge">
            {decisions.map(({id, action, actor, comment, requirements, at}) => {
                const [icon, verb] = ACTIONS[action];
                const lapse: Lapse | undefined = lapses.get(id);

                return (
                    <li key={id} className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 border-b border-rule py-2.5">
                        <Icon
                            name={icon}
                            className={`mt-[3px] ${action === "overridden" ? "text-warn" : "text-ink-mute"}`}
                        />
                        <div className="min-w-0">
                            <p>
                                <span className={lapse === undefined ? "" : "text-ink-mute line-through"}>
                                    <span className="font-semibold">{actor.name}</span> {verb}
                                </span>
                                {actor.kind === "token" && <span className="text-note text-ink-mute"> API token</span>}
                                <span className="ml-2 text-note text-ink-mute"><Moment at={at} /></span>
                            </p>
                            {comment !== undefined && comment !== "" && (
                                <p className="max-w-3xl break-words whitespace-pre-wrap text-ink-soft">{comment}</p>
                            )}
                            {action === "overridden" && (
                                <p className="text-note text-warn">
                                    {requirements.length === 1
                                        ? "Went without 1 requirement"
                                        : `Went without ${requirements.length} requirements`}
                                </p>
                            )}
                            {lapse !== undefined && <p className="text-note text-warn">{LAPSES[lapse]}</p>}
                        </div>
                    </li>
                );
            })}
        </ol>
    );
}
