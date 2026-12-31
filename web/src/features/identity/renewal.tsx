import {useNavigate, useRouterState} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {Button} from "@/ui/button";
import {Callout} from "@/ui/notice";

/** Says what needs a recent sign-in, and offers one that returns here. */
export function Renewal({children}: {readonly children: ReactNode}): ReactElement {
    const navigate = useNavigate();
    const next: string = useRouterState({select: ({location}) => location.pathname});

    return (
        <div className="mb-6 max-w-2xl">
            <Callout>
                <div className="flex flex-wrap items-center justify-between gap-3">
                    <span>{children}</span>
                    <Button small onClick={() => void navigate({to: "/sign-in", search: {next}})}>Sign in again</Button>
                </div>
            </Callout>
        </div>
    );
}
