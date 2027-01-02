import type {ReactElement} from "react";

import {Button} from "@/ui/button";
import {Copy} from "@/ui/copy";

interface CodeProps {
    readonly codes: readonly string[];
    readonly onDone: () => void;
}

/** Recovery codes, which the server returns only once. */
export function CodeList({codes, onDone}: CodeProps): ReactElement {
    return (
        <>
            <div className="grid grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                <p>
                    Keep these recovery codes somewhere safe, such as a password manager. Each one signs you in once if
                    you lose your second factor.
                </p>
                <ul
                    aria-label="Recovery codes"
                    className="grid grid-cols-2 gap-x-6 gap-y-1.5 border-y border-rule py-3 font-mono text-code"
                >
                    {codes.map(code => <li key={code} className="break-all">{code}</li>)}
                </ul>
                <div><Copy shown value={codes.join("\n")} label="Copy recovery codes" /></div>
                <p className="text-ink-soft">They are not shown again.</p>
            </div>
            <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                <Button tone="primary" onClick={onDone}>I saved them</Button>
            </footer>
        </>
    );
}
