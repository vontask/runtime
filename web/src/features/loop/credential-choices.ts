import {traceLineage, type Permission, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import type {Workspace} from "@/app/workspace";

import type {LiveChange} from "./loop-text";

export type Credential = Schema<"LoopCredential">;
export type CredentialChoice = Schema<"LoopCredentialChoice">;
type LoopPlace = Schema<"LoopPlace">;

interface ChoiceText {
    readonly label: string;
    readonly title: string;
    /** What becomes of the value, said before anybody decides. */
    readonly effect: string;
}

export const CHOICES: Readonly<Record<CredentialChoice, ChoiceText>> = {
    adopt: {
        label: "Store as secret",
        title: "Store as secret?",
        effect: "The machine sends the value to Runtime, which stores it encrypted as a new secret. The configuration "
            + "refers to that secret, and the running file stays as it is.",
    },
    map: {
        label: "Use existing secret",
        title: "Use an existing secret?",
        effect: "The configuration refers to the secret that you choose. The value on the machine is neither read nor "
            + "stored.",
    },
    rotate: {
        label: "Update the secret",
        title: "Update the secret?",
        effect: "The machine sends the value to Runtime, where it becomes the next version of the secret that the "
            + "configuration already refers to here.",
    },
    except: {
        label: "Not a credential",
        title: "Not a credential?",
        effect: "A detection rule for exactly this place says that the value is ordinary. The rule joins the detection "
            + "policy, and removing it there protects the value again.",
    },
};

const REQUIRED: Readonly<Record<CredentialChoice, readonly Permission[]>> = {
    adopt: ["secret.write"],
    map: ["secret.use", "secret.read"],
    rotate: ["secret.write"],
    except: ["policy.manage", "secret.declassify"],
};

/** Everywhere that a new secret or an exception may go, from the application itself up to the whole workspace. */
export function listPlaces(
    node: ScopeNode | undefined,
    environmentId: string | undefined,
    choice: CredentialChoice,
    can: Workspace["can"],
): readonly LoopPlace[] {
    return traceLineage(node)
        .toReversed()
        .flatMap(({scope}): readonly LoopPlace[] => [
            ...(environmentId === undefined ? [] : [{scopeId: scope.id, environmentId}]),
            {scopeId: scope.id},
        ])
        .filter(place => REQUIRED[choice].every(permission => can(permission, place)));
}

/** The decisions that a credential leaves open and that the viewer may take. The server checks them again. */
export function listChoices(
    credential: Credential,
    change: Pick<LiveChange, "applicationId" | "environmentId">,
    {can, holds, findScope}: Pick<Workspace, "can" | "holds" | "findScope">,
): readonly CredentialChoice[] {
    const {applicationId, environmentId} = change;
    const {decisions, latest, place, secret} = credential;
    const node: ScopeNode | undefined = findScope(applicationId);
    const writable: boolean = can("config.write", {scopeId: applicationId, environmentId});

    if (latest?.state === "waiting") {
        return [];
    }

    return decisions.filter(choice => {
        switch (choice) {
            case "adopt":
                return writable && listPlaces(node, place?.environmentId, choice, can).length > 0;
            case "map":
                return writable && REQUIRED.map.every(holds);
            case "rotate":
                // The place of a secret is hidden from those who cannot read it, so the server decides alone then.
                return writable && (secret?.scopeId === undefined
                    ? holds("secret.write")
                    : can("secret.write", secret));
            case "except":
                return listPlaces(node, environmentId, choice, can).length > 0;
        }
    });
}

export function identifyPlace({scopeId, environmentId}: LoopPlace): string {
    return `${scopeId}/${environmentId ?? ""}`;
}

export function identifyKey(key: readonly string[]): string {
    return key.join("\0");
}

export function nameCredential({key, line}: Pick<Credential, "key" | "line">): string {
    if (key.length > 0) {
        return key.join(".");
    }

    return line === undefined ? "The whole file" : `Line ${line}`;
}

/** What one form says about every credential that it decides. */
export interface ChoiceForm {
    readonly choice: CredentialChoice;
    readonly name: string;
    readonly place: LoopPlace | undefined;
    readonly secretId: string;
    /** The confirmation of the uses that the viewer has agreed to. */
    readonly agreed: string | undefined;
}

/** Writes one item for each credential of each change. All of the changes hold the same content. */
export function writeItems(
    credentials: readonly Credential[],
    changeIds: readonly string[],
    digest: string,
    {choice, name, place, secretId, agreed}: ChoiceForm,
): Schema<"LoopCredentialItem">[] {
    const placed: boolean = choice === "adopt" || choice === "except";
    // A name belongs to one credential, so several of them get theirs by default.
    const named: boolean = (choice === "adopt" || choice === "map") && credentials.length === 1 && name.trim() !== "";

    return changeIds.flatMap(changeId => credentials.map((credential): Schema<"LoopCredentialItem"> => ({
        changeId,
        digest,
        key: credential.key,
        decision: choice,
        ...(named ? {name: name.trim()} : {}),
        ...(placed && place !== undefined ? {place} : {}),
        ...(choice === "map" ? {secretId} : {}),
        ...(choice === "rotate" && agreed !== undefined ? {confirmation: agreed} : {}),
    })));
}
