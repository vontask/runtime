import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Status} from "@/ui/status";

import {summarisePermissions, targetLabel} from "./access-text";

/** What each person would gain and lose. Losses are marked, because they can stop somebody's work. */
export function BulkPreview({preview}: {readonly preview: Schema<"AccessBulkPreview">}): ReactElement {
    const {approvalsRequired, changes: {add, update, remove}, people} = preview;

    return (
        <div className="grid gap-3 rounded-sm border border-rule bg-sunk p-3">
            <div className="flex flex-wrap items-center gap-3">
                <Status tone={approvalsRequired ? "waiting" : "settled"}>
                    {approvalsRequired ? "A policy requires approval; apply cannot continue" : "Ready to apply"}
                </Status>
                <span className="text-note text-ink-mute">{add} added, {update} changed, {remove} removed</span>
            </div>
            {people.length === 0
                ? <p className="text-ink-soft">Nobody gains or loses anything.</p>
                : (
                    <ul className="grid gap-2">
                        {people.map(({subject, gains, loses}) => (
                            <li key={`${subject.kind}:${subject.id}`}>
                                <p className="font-medium">{subject.name}</p>
                                {gains.map((gain, index) => (
                                    <p key={`gain:${gain.target.id}:${index}`} className="text-note">
                                        Gains {summarisePermissions(gain.permissions)} on {targetLabel(gain.target)}
                                    </p>
                                ))}
                                {loses.map((lose, index) => (
                                    <p key={`lose:${lose.target.id}:${index}`} className="text-note text-warn">
                                        Loses {summarisePermissions(lose.permissions)} on {targetLabel(lose.target)}
                                    </p>
                                ))}
                            </li>
                        ))}
                    </ul>
                )}
        </div>
    );
}
