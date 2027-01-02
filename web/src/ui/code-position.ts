import type {Text} from "@codemirror/state";

/** One end of the selection, as people count: both numbers start at one. */
export interface CodePoint {
    readonly line: number;
    readonly column: number;
}

/**
 * Where somebody is in a file. Lines and columns also make sense in another version of it, such as the one in the
 * configuration, whereas offsets would move with every difference before them.
 */
export interface CodePosition {
    readonly anchor: CodePoint;
    readonly head: CodePoint;
    /** The first line in view, and how far it is scrolled out at the top. */
    readonly top: number;
    readonly shift: number;
}

export function measurePoint(text: Text, offset: number): CodePoint {
    const line = text.lineAt(offset);

    return {line: line.number, column: offset - line.from + 1};
}

/** Finds the nearest place that the text has. */
export function resolvePoint(text: Text, {line, column}: CodePoint): number {
    const found = text.line(Math.min(Math.max(1, line), text.lines));

    return Math.min(found.from + Math.max(1, column) - 1, found.to);
}
