import type {IconName} from "@/ui/icon";

const POINT_ICONS: ReadonlySet<string> = new Set([
    "activity",
    "overview",
    "instance",
    "agent",
    "capacity",
    "release",
    "template",
    "database",
    "warning",
    "archive",
    "file",
    "asset",
    "transfer",
    "workflow",
]);

/** Maps a manifest icon name onto a dashboard icon, falling back to the generic extension icon. */
export function pointIcon(icon: string | undefined): IconName {
    return icon !== undefined && POINT_ICONS.has(icon) ? icon as IconName : "template";
}
