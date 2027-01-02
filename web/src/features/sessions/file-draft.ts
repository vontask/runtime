/** The content of a file at one moment, as the machine holds it. */
export interface FileVersion {
    readonly content: string;
    readonly digest: string;
}

/** Another change that was found while saving. The version is missing if the file was deleted. */
export interface FileRival {
    readonly version: FileVersion | undefined;
}

/**
 * Text that somebody is editing. It leaves this state only through `openDraft`, so no answer from the machine can
 * replace what they wrote.
 */
export interface FileDraft {
    /** What the text is based on. Missing if saving has to create the file. */
    readonly base: FileVersion | undefined;
    readonly text: string;
    readonly rival: FileRival | undefined;
}

export interface FileWrite {
    readonly content: string;
    /** Makes the change fail if the file no longer has this digest. */
    readonly expected?: string;
}

/** A text file can hold at most this many bytes. */
export const TEXT_LIMIT = 1024 * 1024;

export function openDraft(version: FileVersion): FileDraft {
    return {base: version, text: version.content, rival: undefined};
}

export function editDraft(draft: FileDraft, text: string): FileDraft {
    return {...draft, text};
}

export function isDirty({base, text}: FileDraft): boolean {
    return base?.content !== text;
}

export function buildWrite({base, text}: FileDraft): FileWrite {
    return {content: text, ...(base === undefined ? {} : {expected: base.digest})};
}

/** Records what was saved. Text typed since then stays, and counts as unsaved. */
export function acceptSave(draft: FileDraft, saved: FileVersion): FileDraft {
    return {base: saved, text: draft.text, rival: undefined};
}

/**
 * Records that the file is no longer what the text is based on. If it already holds this text, an earlier attempt was
 * saved although its answer never arrived, so there is nothing to decide.
 */
export function raiseConflict(draft: FileDraft, theirs: FileVersion | undefined): FileDraft {
    return theirs?.content === draft.text ? acceptSave(draft, theirs) : {...draft, rival: {version: theirs}};
}

/**
 * Takes up text that was left unsaved. The machine may hold another version by now, which saving must not hide. Text
 * without changes gives way to what was just read.
 */
export function resumeDraft(draft: FileDraft, opened: FileVersion): FileDraft {
    if (!isDirty(draft)) {
        return openDraft(opened);
    }

    return draft.base?.digest === opened.digest ? draft : raiseConflict(draft, opened);
}

/** Keeps the text and lets it replace the other version. A third change in the meantime is still detected. */
export function keepText({text, rival}: FileDraft): FileDraft {
    return {base: rival?.version, text, rival: undefined};
}

/** The editor joins lines with a line feed, so a file that uses another ending gets its own back when it is saved. */
export type LineEnding = "\n" | "\r\n" | "mixed";

export function detectEnding(content: string): LineEnding {
    const feeds: number = content.split("\n").length - 1;
    const pairs: number = content.split("\r\n").length - 1;
    const returns: number = content.split("\r").length - 1;

    if (returns === 0) {
        return "\n";
    }

    return feeds === pairs && returns === pairs ? "\r\n" : "mixed";
}

export function showLines(content: string, ending: LineEnding): string {
    return ending === "\r\n" ? content.replaceAll("\r\n", "\n") : content;
}

export function restoreLines(text: string, ending: LineEnding): string {
    return ending === "\r\n" ? text.replaceAll("\n", "\r\n") : text;
}
