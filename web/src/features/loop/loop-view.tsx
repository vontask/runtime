import type {ReactElement} from "react";

import type {LoopPlace} from "@/api/queries";
import {FileList} from "@/features/discovery/file-list";
import {SearchList} from "@/features/discovery/search-list";
import {Choice} from "@/ui/field";

import {useAddress} from "./address";
import {ChangeList} from "./change-list";
import {SuspensionNote} from "./loop-page";
import {TargetList} from "./target-list";

type Subject = "group" | "application" | "instance";

type Panel = "changes" | "state" | "files" | "searches";

interface PanelText {
    readonly value: Panel;
    readonly label: string;
}

const PANELS: readonly PanelText[] = [
    {value: "changes", label: "Edits"},
    {value: "state", label: "Applications"},
    {value: "files", label: "Other files"},
    {value: "searches", label: "Searches"},
];

const HIDDEN = {
    group: [],
    application: ["application"],
    instance: ["application", "instance"],
} as const satisfies Record<Subject, readonly ("application" | "instance")[]>;

interface ViewProps {
    readonly place: LoopPlace;
    readonly subject: Subject;
}

/** What the live changes page shows for the whole workspace, for one group, application, or instance. */
export function LoopView({place, subject}: ViewProps): ReactElement {
    const [{show}, updateAddress] = useAddress();

    // Detection belongs to an application in an environment, which an instance only shares.
    const panels: readonly PanelText[] = PANELS.filter(({value}) => value !== "state" || subject !== "instance");
    const panel: Panel = panels.find(({value}) => value === show)?.value ?? "changes";

    return (
        <>
            <div className="mb-3">
                <Choice
                    label="Live changes"
                    value={panel}
                    options={panels}
                    onChange={value => updateAddress({
                        show: value === "changes" ? undefined : value,
                        state: undefined,
                        search: undefined,
                    })}
                />
            </div>
            {panel !== "state" && <SuspensionNote place={place} />}
            {panel === "changes" && <ChangeList key={panel} place={place} hidden={HIDDEN[subject]} />}
            {panel === "state" && <TargetList place={place} />}
            {panel === "files" && <FileList key={panel} place={place} hidden={HIDDEN[subject]} />}
            {panel === "searches" && <SearchList place={place} single={subject === "instance"} />}
        </>
    );
}
