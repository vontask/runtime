import type {Permission, Place} from "@/api/access";
import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import type {IconName} from "@/ui/icon";

import type {LiveChange} from "./loop-text";

export type LoopAction = Schema<"LoopDecision">["action"];

interface ActionText {
    readonly label: string;
    readonly icon: IconName;
    /** Completes "2 changes ...". */
    readonly done: string;
    readonly file: string;
    readonly configuration: string;
}

export const ACTIONS: Readonly<Record<LoopAction, ActionText>> = {
    publish: {
        label: "Publish to configuration",
        icon: "check",
        done: "published",
        file: "The running file stays as it is. Other instances receive the content with their next deployment.",
        configuration: "The change becomes part of the configuration in a new revision.",
    },
    propose: {
        label: "Ask for approval",
        icon: "draft",
        done: "sent for approval",
        file: "The running file stays as it is while the change request is open.",
        configuration: "Nothing changes until the change request has been approved and published.",
    },
    restore: {
        label: "Undo on the instance",
        icon: "revert",
        done: "undone",
        file: "The running file is backed up and replaced with the published content. An application that "
            + "reads the file only on start notices this after a restart.",
        configuration: "The configuration stays as it is.",
    },
    keep: {
        label: "Keep on this instance",
        icon: "lock",
        done: "kept",
        file: "The running file stays as it is. If it is edited again, the new content is listed as another live change.",
        configuration: "The configuration stays as it is, so the next deployment replaces the file.",
    },
    retry: {
        label: "Check again",
        icon: "restart",
        done: "checked again",
        file: "The running file stays as it is.",
        configuration: "Runtime compares the edit with the current configuration and applies the policy again.",
    },
};

/** What a decision does to a file that is gone, where the ordinary text would speak of a running one. */
const ABSENCE: Readonly<Record<LoopAction, Pick<ActionText, "file" | "configuration">>> = {
    publish: {
        file: "The file stays away on this instance. The next deployment removes it from the others as well.",
        configuration: "A new revision takes the file out of the application’s configuration.",
    },
    propose: {
        file: "The file stays away while the change request is open.",
        configuration: "The change request takes the file out of the application’s configuration once it is published.",
    },
    restore: {
        file: "The published file is written again.",
        configuration: ACTIONS.restore.configuration,
    },
    keep: {
        file: "The file stays away until the next deployment writes it again.",
        configuration: "The configuration stays as it is and still contains the file.",
    },
    retry: ACTIONS.retry,
};

/** What a decision does where another version took the place of a file under a new name. */
const SUCCESSION: Readonly<Partial<Record<LoopAction, Pick<ActionText, "file" | "configuration">>>> = {
    publish: {
        file: "The files stay as they are. Other instances receive the new version with their next deployment.",
        configuration: "A new revision removes the old file and adds the new version.",
    },
    propose: {
        file: "The files stay as they are while the change request is open.",
        configuration: "The change request removes the old file and adds the new version once it is published.",
    },
    restore: {
        file: "The old file is written again. The new one stays outside the configuration, so remove it if the "
            + "application would load both.",
        configuration: ACTIONS.restore.configuration,
    },
};

/** Says what happens to the running file and to the configuration before anybody decides. */
export function describeEffect(
    action: LoopAction,
    changes: readonly LiveChange[],
): Pick<ActionText, "file" | "configuration"> {
    const renamed: boolean = changes.length > 0 && changes.every(({successor}) => successor !== undefined);
    const succession = renamed ? SUCCESSION[action] : undefined;

    if (succession !== undefined) {
        return succession;
    }

    const absent: boolean = changes.length > 0 && changes.every(change => change.form === "missing");

    if (absent) {
        return ABSENCE[action];
    }

    const overruling: boolean = (action === "publish" || action === "propose")
        && changes.some(({reason}) => reason === "source_changed");

    const {file, configuration} = ACTIONS[action];

    return overruling
        ? {file, configuration: `${configuration} Where both sides changed the same key, the machine’s value wins.`}
        : {file, configuration};
}

const ORDER: readonly LoopAction[] = ["publish", "propose", "restore", "keep", "retry"];

type Can = (permission: Permission, place: Place) => boolean;

/** Nobody can publish past these, so the configuration or the file has to change first. */
const BARRIERS: ReadonlySet<string> = new Set([
    "validation_failed", "unsupported_document", "invalid_change", "upload_pending", "overridden", "credential",
    "asset_too_large", "credentials_detected",
]);

/** What the state of a change leaves open, whoever decides. */
function listPossible({state, form, reason}: LiveChange): readonly LoopAction[] {
    if (state === "published" || state === "restored" || state === "superseded" || state === "proposed") {
        return [];
    }

    if (form === "withheld") {
        return state === "kept" ? ["restore"] : ["restore", "keep"];
    }

    if (reason === "suspended") {
        return ["keep"];
    }

    const barred: boolean = BARRIERS.has(reason ?? "");

    return ORDER.filter(action => (!barred || (action !== "publish" && action !== "propose"))
        && (action !== "keep" || state !== "kept")
        && (action !== "retry" || state !== "observed"));
}

/** What the viewer may do with one change. The server decides again on every request. */
export function listActions(change: LiveChange, can: Can): readonly LoopAction[] {
    const place: Place = {scopeId: change.applicationId, environmentId: change.environmentId};

    if (!can("config.write", place)) {
        return [];
    }

    return listPossible(change).filter(action => action !== "publish" || can("config.publish", place));
}

/** The actions that at least one of several changes allows. The others are then answered one by one. */
export function joinActions(changes: readonly LiveChange[], can: Can): readonly LoopAction[] {
    const allowed: ReadonlySet<LoopAction> = new Set(changes.flatMap(change => listActions(change, can)));

    return ORDER.filter(action => allowed.has(action));
}

/** One edit, with every instance that holds exactly the same content. */
export interface ChangeGroup {
    readonly change: LiveChange;
    readonly peers: readonly LiveChange[];
}

/** Lists an edit once, however many instances of the application made it. */
export function groupChanges(changes: readonly LiveChange[]): readonly ChangeGroup[] {
    const groups: {readonly change: LiveChange; readonly peers: LiveChange[]}[] = [];
    const paths = new Map<string, (typeof groups)[number][]>();

    for (const change of changes) {
        const {applicationId, environmentId, path, state, instanceId} = change;
        const key: string = JSON.stringify([applicationId, environmentId, path, state]);
        const known = paths.get(key) ?? [];
        const match = known.find(group => group.change.instances?.includes(instanceId) === true);

        if (match !== undefined) {
            match.peers.push(change);

            continue;
        }

        const group = {change, peers: []};

        groups.push(group);
        paths.set(key, [...known, group]);
    }

    return groups;
}

/** Names the instances behind an edit, some of which another page of the list may hold. */
export function nameInstances({change, peers}: ChangeGroup): string {
    const others: number = Math.max(change.instances?.length ?? 0, peers.length);

    if (others === 0) {
        return change.instanceName;
    }

    return others === 1 && peers[0] !== undefined
        ? `${change.instanceName} and ${peers[0].instanceName}`
        : `${change.instanceName} and ${countNoun(others, "other instance")}`;
}
