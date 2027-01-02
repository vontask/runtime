import {Link} from "@tanstack/react-router";
import {useEffect} from "react";
import type {ReactElement} from "react";

import {useKeep, type FileKeep} from "./file-keep";
import {listParents} from "./file-nodes";

const TRAIL = "trail";

export interface CrumbStep {
    readonly name: string;
    readonly path: string;
}

function nameEntry(path: string): string {
    return path.slice(path.lastIndexOf("/") + 1);
}

/** Lists the folders above a path, beginning with the top. */
export function listSteps(root: string, path: string): readonly CrumbStep[] {
    return path === ""
        ? []
        : [{name: root, path: ""}, ...listParents(path).map(folder => ({name: nameEntry(folder), path: folder}))];
}

/** Moves the focus to the name of the open entry, once an editor that had it has closed. */
export function focusPlace(): void {
    document.querySelector<HTMLElement>("[data-place]")?.focus();
}

interface CrumbProps {
    readonly steps: readonly CrumbStep[];
    readonly name: string;
    /** The path of the open folder or file. */
    readonly place: string;
    readonly folder?: boolean;
}

/** The way to an open folder or file. Every folder in it can be opened. */
export function FileCrumbs({steps, name, place, folder = false}: CrumbProps): ReactElement {
    const keep: FileKeep = useKeep();

    // The link that was followed is gone. Going back returns to the entry that was opened, and otherwise the new place
    // takes over the focus and is read out.
    useEffect(() => {
        // Folders and files are different components, so the previous place outlives both of them.
        const previous: unknown = keep.read(TRAIL, "place");
        const active: Element | null = document.activeElement;

        keep.write(TRAIL, "place", place);

        // A tree keeps the focus while somebody moves through it with the keyboard.
        if (typeof previous !== "string" || active?.closest("[role=tree]")) {
            return;
        }

        // The name is drawn again once the file has loaded, and the focus was on the one that this replaced.
        if (previous === place) {
            if (active === null || active === document.body) {
                focusPlace();
            }

            return;
        }

        const inside: string = place === "" ? "" : `${place}/`;
        const [child = ""] = previous.startsWith(inside) ? previous.slice(inside.length).split("/") : [];

        const link: HTMLElement | null = child === "" || !folder
            ? null
            : document.querySelector(`a[data-entry="${CSS.escape(`${inside}${child}`)}"]`);

        // Beside a tree the list is there but hidden, and cannot take the focus.
        if (link === null || link.getClientRects().length === 0) {
            focusPlace();
        } else {
            link.focus();
        }
    }, [keep, place, folder]);

    return (
        <nav aria-label="Folder" className="min-w-0">
            <ol className="flex flex-wrap items-center gap-x-1.5">
                {steps.map(({name: label, path}) => (
                    <li key={path} className="flex items-center gap-1.5">
                        <Link
                            to="."
                            search={previous => ({
                                ...previous,
                                path: path === "" ? undefined : path,
                                file: undefined,
                                item: undefined,
                            })}
                            className="break-all text-ink-soft decoration-edge underline-offset-3 hover:text-ink hover:underline pointer-coarse:py-1"
                        >
                            {label}
                        </Link>
                        <span aria-hidden="true" className="text-ink-mute">/</span>
                    </li>
                ))}
                <li>
                    <h2
                        data-place=""
                        tabIndex={-1}
                        aria-current="page"
                        className="font-medium break-all outline-none"
                    >
                        {name}
                    </h2>
                </li>
            </ol>
        </nav>
    );
}
