import {useQuery} from "@tanstack/react-query";
import {Link, useSearch} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {principalQuery} from "@/api/queries";
import {buttonClass} from "@/ui/button";
import {Failure, Pending, Refusal} from "@/ui/notice";
import {Page} from "@/ui/page";

import {explainArrival} from "./entry";
import {SecurityPanel} from "./security-panel";

/** The account outside any workspace, which is where a provider sends somebody back after linking. */
export function AccountPage(): ReactElement {
    const {data, error, refetch} = useQuery(principalQuery);
    const failure: string | undefined = useSearch({strict: false, select: search => search.error});

    return (
        <main className="mx-auto min-h-dvh max-w-4xl bg-sheet">
            <Page
                title="Your account"
                summary={data?.user?.email}
                actions={<Link to="/" className={buttonClass()}>Go to your workspace</Link>}
            >
                <div className="grid gap-6">
                    <Refusal error={explainArrival(failure)} />
                    {error !== null && <Failure error={error} subject="your account" retry={refetch} />}
                    {data === undefined && error === null && <Pending />}
                    {data?.kind === "user" && <SecurityPanel user={data.user} />}
                </div>
            </Page>
        </main>
    );
}
