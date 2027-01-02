import type {IconName} from "@/ui/icon";

import type {NodeKind} from "./file-nodes";

const TYPES: Readonly<Record<string, IconName>> = {
    yaml: "file-data",
    yml: "file-data",
    json: "file-data",
    toml: "file-settings",
    properties: "file-settings",
    conf: "file-settings",
    cfg: "file-settings",
    ini: "file-settings",
    env: "file-settings",
    txt: "file-text",
    md: "file-text",
    log: "file-text",
    sh: "console",
    bash: "console",
    bat: "console",
    jar: "asset",
    zip: "archive",
    gz: "archive",
    tgz: "archive",
    tar: "archive",
    png: "file-image",
    jpg: "file-image",
    jpeg: "file-image",
    gif: "file-image",
    webp: "file-image",
    svg: "file-image",
    db: "database",
    sqlite: "database",
};

/** Shows what kind of file a name stands for. The shape carries it, so no file type needs a colour. */
export function pickIcon(name: string, kind: NodeKind, open = false): IconName {
    switch (kind) {
        case "folder":
            return open ? "folder-open" : "folder";
        case "link":
            return "link";
        case "other":
            return "warning";
        case "file":
            return TYPES[name.slice(name.lastIndexOf(".") + 1).toLowerCase()] ?? "file";
    }
}
