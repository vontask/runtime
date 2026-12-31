import {useId, useState} from "react";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {canExempt, ExceptionDialog, type ExceptionSubject} from "@/features/governance/exception-dialog";
import {Button} from "@/ui/button";

interface ReviewProps {
    readonly subject: ExceptionSubject;
    /** Undefined where there is nothing to decide, because the value stays protected anyway. */
    readonly onKeep?: (() => void) | undefined;
}

/** What somebody can do about a value or file that detection took for a credential. */
export function FindingReview({subject, onKeep}: ReviewProps): ReactElement {
    const {can} = useWorkspace();
    const [exempting, setExceptionOpen] = useState(false);
    const note: string = useId();

    return (
        <div className="mt-2 grid gap-1.5">
            <div className="flex flex-wrap gap-2">
                {onKeep !== undefined && <Button small icon="lock" onClick={onKeep}>Keep protected</Button>}
                <Button small icon="secret" disabled aria-describedby={note}>Adopt as secret</Button>
                {canExempt(subject, can) && (
                    <Button small onClick={() => setExceptionOpen(true)}>Not a credential</Button>
                )}
            </div>
            <p id={note} className="text-note text-ink-mute">
                Adopting a single value is not available yet. Until then, store it as a secret yourself and refer to it
                in the configuration.
            </p>
            {exempting && <ExceptionDialog subject={subject} onClose={() => setExceptionOpen(false)} />}
        </div>
    );
}
