import type {Schema} from "@/api/client";
import type {AccessFilter} from "@/api/queries";

export type FilterState = {
    readonly subjectId: string;
    readonly role: string;
    readonly permission: string;
    readonly scopeId: string;
    readonly groupId: string;
    readonly instanceId: string;
    readonly environmentId: string;
    readonly origin: string;
};

export const EMPTY_FILTER: FilterState = {
    subjectId: "", role: "", permission: "", scopeId: "", groupId: "", instanceId: "", environmentId: "", origin: "",
};

/** Leaves out every filter that is not set, as the server expects. */
export function toFilter(state: FilterState): AccessFilter {
    return {
        ...(state.subjectId === "" ? {} : {subjectId: state.subjectId}),
        ...(state.role === "" ? {} : {role: state.role}),
        ...(state.permission === "" ? {} : {permission: state.permission as Schema<"Permission">}),
        ...(state.scopeId === "" ? {} : {scopeId: state.scopeId}),
        ...(state.groupId === "" ? {} : {groupId: state.groupId}),
        ...(state.instanceId === "" ? {} : {instanceId: state.instanceId}),
        ...(state.environmentId === "" ? {} : {environmentId: state.environmentId}),
        ...(state.origin === "" ? {} : {origin: state.origin as Schema<"AccessOrigin">}),
    };
}
