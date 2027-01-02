import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";

/** Names a group or application by its position. The fallback covers what the viewer cannot see. */
export function usePlaceName(): (scopeId: string, fallback: string) => string {
    const {name, findScope} = useWorkspace();

    return (scopeId, fallback) => {
        const node = findScope(scopeId);

        if (node === undefined) {
            return fallback;
        }

        return node.scope.kind === "root" ? "Whole workspace" : describePath(node, name);
    };
}
