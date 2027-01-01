import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Callout} from "@/ui/notice";

interface ViolationProps {
    readonly title: string;
    readonly violations: readonly Schema<"Violation">[];
    /** Names applications that are not in use. */
    readonly nameFormer?: (scopeId: string) => string | undefined;
    /** Offers what resolves a violation in place. */
    readonly renderAction?: (violation: Schema<"Violation">) => ReactNode;
}

export function Violations({title, violations, nameFormer, renderAction}: ViolationProps): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();

    return (
        <div className="mb-3">
            <Callout tone="warning">
                <p className="font-semibold">{title}</p>
                <ul className="mt-1 grid gap-1">
                    {violations.map((violation, index) => {
                        const {code, message, path, applicationId, environmentId} = violation;

                        const application = applicationId === undefined
                            ? undefined
                            : findScope(applicationId)?.scope.name ?? nameFormer?.(applicationId);

                        const environment = findEnvironment(environmentId)?.name;

                        return (
                            <li key={`${code}/${path ?? ""}/${applicationId ?? ""}/${index}`}>
                                {code === "credentials_detected" && path !== undefined && (
                                    <code className="mr-2 font-mono text-code break-all">{path}</code>
                                )}
                                {message}
                                {application !== undefined && (
                                    <span> ({application}{environment === undefined ? "" : ` in ${environment}`})</span>
                                )}
                                {renderAction !== undefined && (
                                    <span className="ml-2 inline-block empty:hidden">{renderAction(violation)}</span>
                                )}
                            </li>
                        );
                    })}
                </ul>
            </Callout>
        </div>
    );
}
