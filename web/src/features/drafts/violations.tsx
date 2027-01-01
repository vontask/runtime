import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Callout} from "@/ui/notice";

interface ViolationProps {
    readonly title: string;
    readonly violations: readonly Schema<"Violation">[];
    /** Names applications that are not in use. */
    readonly nameFormer?: (scopeId: string) => string | undefined;
}

export function Violations({title, violations, nameFormer}: ViolationProps): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();

    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">{title}</p>
                <ul className="mt-1 grid gap-1">
                    {violations.map(({code, message, path, applicationId, environmentId}, index) => {
                        const application = applicationId === undefined
                            ? undefined
                            : findScope(applicationId)?.scope.name ?? nameFormer?.(applicationId);

                        const environment = findEnvironment(environmentId)?.name;

                        return (
                            <li key={`${code}/${path ?? ""}/${applicationId ?? ""}/${index}`}>
                                {message}
                                {application !== undefined && (
                                    <span> ({application}{environment === undefined ? "" : ` in ${environment}`})</span>
                                )}
                            </li>
                        );
                    })}
                </ul>
            </Callout>
        </div>
    );
}
