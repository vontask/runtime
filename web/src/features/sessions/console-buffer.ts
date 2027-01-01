import type {Schema} from "@/api/client";

import {countCells} from "./ansi-text";

type Output = Schema<"ConsoleOutput">;

interface LineRow {
    readonly key: number;
    readonly kind: "line";
    readonly position: number;
    readonly at: string;
    readonly stream: Schema<"ConsoleLine">["stream"];
    readonly text: string;
    readonly cells: number;
}

/** Lines that the application wrote faster than the agent could record them. */
interface DroppedRow {
    readonly key: number;
    readonly kind: "dropped";
    readonly position: number;
    readonly at: string;
    readonly count: number;
}

/** Output that was deleted before this page could read it. */
interface LostRow {
    readonly key: number;
    readonly kind: "lost";
}

/** A command sent from this page. It exists nowhere else. */
interface CommandRow {
    readonly key: number;
    readonly kind: "command";
    readonly text: string;
    readonly cells: number;
}

export type ConsoleRow = LineRow | DroppedRow | LostRow | CommandRow;

export interface BufferView {
    readonly rows: readonly ConsoleRow[];
    /** Older output exists on the machine. */
    readonly earlier: boolean;
    /** Newer output exists that is not held here, so the last row is not the newest. */
    readonly behind: boolean;
    /** Lines that arrived while the reader looked at something older. */
    readonly unseen: number;
}

export interface BufferLimits {
    readonly rows: number;
    readonly characters: number;
}

/** A line can hold 8 KiB, so the number of lines alone would not bound the memory. */
export const LIMITS: BufferLimits = {rows: 10_000, characters: 4 * 1024 * 1024};

let sequence = 0;

function measureRow(row: ConsoleRow): number {
    return "text" in row ? row.text.length : 0;
}

export function createRows({lines}: Pick<Output, "lines">): ConsoleRow[] {
    return lines.map(({position, at, stream, text, dropped}): ConsoleRow => dropped > 0
        ? {key: ++sequence, kind: "dropped", position, at, count: dropped}
        : {key: ++sequence, kind: "line", position, at, stream, text, cells: countCells(text)});
}

export function findPosition(rows: readonly ConsoleRow[]): number | undefined {
    const first = rows.find(row => row.kind === "line" || row.kind === "dropped");

    return first === undefined || !("position" in first) ? undefined : first.position;
}

/**
 * Holds one continuous part of the output. While the reader follows, the oldest rows make room for new ones. While
 * they read something older, nothing they could be looking at is removed: once the buffer is full, new output is only
 * counted.
 */
export class ConsoleBuffer {
    private rows: ConsoleRow[] = [];

    private characters = 0;

    private unseen = 0;

    private earlier = false;

    private behind = false;

    public constructor(private readonly limits: BufferLimits = LIMITS) {}

    public clear(): void {
        this.rows = [];
        this.characters = 0;
        this.unseen = 0;
        this.earlier = false;
        this.behind = false;
    }

    /** Adds output that follows what is held. `held` says that the reader is looking at something older. */
    public append(output: Output, held: boolean): void {
        const lines: number = output.lines.reduce((total, {dropped}) => total + Math.max(1, dropped), 0);

        if (this.rows.length === 0) {
            // A reader who starts in the middle came from a line that others precede.
            this.earlier = output.earlier || held;
        }

        if (held) {
            this.unseen += lines;
        }

        if (this.behind) {
            return;
        }

        if (output.lost) {
            this.pushRows([{key: ++sequence, kind: "lost"}]);
        }

        this.pushRows(createRows(output));

        if (!this.exceeds()) {
            return;
        }

        if (held) {
            this.dropNewest();
        } else {
            this.dropOldest();
        }
    }

    /** Adds output that precedes what is held. */
    public prepend(output: Output): void {
        const added: ConsoleRow[] = createRows(output);

        if (output.lost) {
            added.unshift({key: ++sequence, kind: "lost"});
        }

        this.rows = [...added, ...this.rows];
        this.characters += added.reduce((total, row) => total + measureRow(row), 0);
        this.earlier = output.earlier;

        if (this.exceeds()) {
            this.dropNewest();
        }
    }

    public echo(command: string): void {
        if (!this.behind) {
            this.pushRows([{key: ++sequence, kind: "command", text: command, cells: countCells(command) + 2}]);
        }
    }

    public catchUp(): void {
        this.unseen = 0;
    }

    public view(): BufferView {
        const {earlier, behind, unseen} = this;

        return {rows: [...this.rows], earlier, behind, unseen};
    }

    private pushRows(added: readonly ConsoleRow[]): void {
        for (const row of added) {
            this.rows.push(row);

            this.characters += measureRow(row);
        }
    }

    private exceeds(): boolean {
        return this.rows.length > this.limits.rows || this.characters > this.limits.characters;
    }

    /** Makes room for a while, so that a flood does not move every row for each message. */
    private dropOldest(): void {
        let count = 0;

        while (count < this.rows.length - 1 && this.exceedsAfter(count)) {
            this.characters -= measureRow(this.rows[count++] as ConsoleRow);
        }

        this.rows = this.rows.slice(count);
        this.earlier = true;
    }

    private exceedsAfter(count: number): boolean {
        return this.rows.length - count > this.limits.rows * 0.9 || this.characters > this.limits.characters * 0.9;
    }

    private dropNewest(): void {
        while (this.rows.length > 1 && this.exceeds()) {
            this.characters -= measureRow(this.rows.pop() as ConsoleRow);
        }

        this.behind = true;
    }
}
