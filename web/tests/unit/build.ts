import type {Scope} from "@/api/access";
import type {Schema} from "@/api/client";

const AT = "2026-11-30T04:20:00Z";

export function scope(id: string, kind: Scope["kind"], parentId?: string): Scope {
    return {
        id,
        kind,
        slug: id,
        name: id.charAt(0).toUpperCase() + id.slice(1),
        path: `/${id}`,
        includes: false,
        createdAt: AT,
        ...(parentId === undefined ? {} : {parentId}),
    };
}

/** root > games > (arena, survival > north) and root > web */
export const scopes: readonly Scope[] = [
    scope("root", "root"),
    scope("games", "group", "root"),
    scope("web", "application", "root"),
    scope("arena", "application", "games"),
    scope("survival", "group", "games"),
    scope("north", "application", "survival"),
];

type Changes = Partial<Omit<Schema<"Instance">, "desired" | "observed">> & {
    readonly desired?: Partial<Schema<"Instance">["desired"]>;
    readonly observed?: Partial<Schema<"Instance">["observed"]>;
};

export function instance({desired, observed, ...rest}: Changes = {}): Schema<"Instance"> {
    return {
        id: "i1",
        name: "north-1",
        applicationId: "north",
        environmentId: "production",
        agentId: "a1",
        ...rest,
        desired: {running: true, removed: false, releaseId: "new", ...desired},
        observed: {state: "running", ready: true, releaseId: "new", drifted: [], ...observed},
    } as Schema<"Instance">;
}
