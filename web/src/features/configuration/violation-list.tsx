import type {ReactElement} from "react";

import type {Violation} from "@/features/templates/template-definition";

/** Lists every reason for a refusal, so that all of them can be corrected in one go. */
export function ViolationList({violations}: {readonly violations: readonly Violation[]}): ReactElement {
    return (
        <ul className="mt-1 grid gap-1">
            {violations.map(({path, message}, index) => (
                <li key={index} className="break-words">
                    {path !== "" && <code className="mr-2 font-mono text-code">{path}</code>}
                    {message}
                </li>
            ))}
        </ul>
    );
}
