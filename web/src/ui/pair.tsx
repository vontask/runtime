import type {ReactElement, ReactNode} from "react";

interface PairProps {
    /** Names what is compared, for example "Release". */
    readonly label: string;
    readonly wanted: ReactNode;
    readonly seen: ReactNode;
    readonly equal: boolean;
    /** Work under way explains the difference, so it does not need a person. */
    readonly moving?: boolean;
}

/**
 * Desired and observed state as one mark. Equal halves fuse into a plain value. Different halves split along a cut and
 * each says which record it came from.
 */
export function Pair({label, wanted, seen, equal, moving = false}: PairProps): ReactElement {
    if (equal) {
        return (
            <span className="inline-flex h-6 items-center whitespace-nowrap">
                <span className="sr-only">{label} matches: </span>
                {seen}
            </span>
        );
    }

    const colour: string = moving ? "bg-sunk text-ink-soft" : "bg-warn-wash text-warn";

    return (
        <span className="inline-flex flex-wrap items-stretch sm:flex-nowrap gap-y-0.5 align-middle text-note whitespace-nowrap">
            <span className="sr-only">{label} differs. </span>
            <span className="cut-end flex h-6 items-center gap-1 rounded-l-xs bg-hover pr-3 pl-2 text-ink">
                <span className="text-ink-mute">wants</span>
                {wanted}
            </span>
            <span className={`cut-start -ml-1 flex h-6 items-center gap-1 rounded-r-xs pr-2 pl-3 ${colour}`}>
                <span>has</span>
                {seen}
            </span>
        </span>
    );
}
