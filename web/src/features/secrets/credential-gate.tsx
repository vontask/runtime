import {createContext, use, useCallback, useMemo, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {ApiError, isCode} from "@/api/client";
import {useToast} from "@/ui/toast";

import {CredentialDialog} from "./credential-dialog";
import {mergeDecisions, readFindings, type Decisions, type Finding, type Site} from "./credential-findings";

/** What a request adds to its body. It is empty until somebody has decided. */
export interface Decided {
    readonly credentials?: Decisions;
}

/**
 * Sends a request whose content the server examines. When the server finds credentials that need a decision, the reader
 * decides in a dialog and the request is sent again.
 */
export type CredentialGate = <Result>(
    site: Site,
    send: (decided: Decided) => Promise<Result>,
) => Promise<Result>;

interface Question {
    readonly site: Site;
    readonly findings: readonly Finding[];
    readonly answer: (decisions: Decisions | undefined) => void;
}

const GateContext = createContext<CredentialGate | null>(null);

export function useCredentialGate(): CredentialGate {
    const gate: CredentialGate | null = use(GateContext);

    if (gate === null) {
        throw new Error("useCredentialGate requires CredentialProvider");
    }

    return gate;
}

function countExtractions({findings = []}: Decisions): number {
    return findings.filter(({action}) => action === "extract").length;
}

export function CredentialProvider({children}: {readonly children: ReactNode}): ReactElement {
    const [question, setQuestion] = useState<Question>();
    const announce = useToast();

    const gate: CredentialGate = useCallback(async (site, send) => {
        let decided: Decided = {};

        for (;;) {
            try {
                const result = await send(decided);
                const count: number = decided.credentials === undefined ? 0 : countExtractions(decided.credentials);

                if (count > 0) {
                    announce(count === 1
                        ? "1 credential stored as a secret"
                        : `${count} credentials stored as secrets`);
                }

                return result;
            } catch (error) {
                const findings: readonly Finding[] = isCode(error, "credentials_detected") && error instanceof ApiError
                    ? readFindings(error.details)
                    : [];

                if (findings.length === 0) {
                    throw error;
                }

                const credentials: Decisions | undefined = await new Promise(resolve => {
                    setQuestion({site, findings, answer: resolve});
                });

                setQuestion(undefined);

                if (credentials === undefined) {
                    throw new ApiError(
                        "credentials_undecided",
                        "Nothing was saved, because the credentials in it still need a decision.",
                        422,
                        {},
                        undefined,
                        {cause: error},
                    );
                }

                // A refusal lists only the first findings, so the next one may ask about others.
                decided = {credentials: mergeDecisions(decided.credentials, credentials)};
            }
        }
    }, [announce]);

    const dialog: ReactElement | null = useMemo(() => question === undefined ? null : (
        <CredentialDialog
            // A second question can replace the first without a pause, and starts with its own choices.
            key={question.findings.map(({id}) => id).join()}
            site={question.site}
            findings={question.findings}
            onDecide={question.answer}
            onClose={() => question.answer(undefined)}
        />
    ), [question]);

    return <GateContext value={gate}>{children}{dialog}</GateContext>;
}
