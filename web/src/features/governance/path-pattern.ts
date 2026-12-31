/**
 * Path patterns as the server reads them. The server decides every path that matters. This copy only answers while
 * somebody writes a rule, so it has to follow `internal/protocol/pattern.go` exactly.
 */

interface ClassReading {
    readonly source: string;
    readonly end: number;
}

function escapeText(text: string): string {
    return text.replace(/[\\^$.*+?()[\]{}|/]/gu, "\\$&");
}

/** Only a class gives a hyphen a meaning, and only there may an expression escape it. */
function escapeMember(letter: string): string {
    return letter === "-" ? "\\-" : escapeText(letter);
}

/** Reads one letter of a bracket expression, or undefined where the expression is malformed. */
function readLetter(letters: readonly string[], index: number): readonly [string, number] | undefined {
    const escaped: boolean = letters[index] === "\\";
    const letter: string | undefined = letters[escaped ? index + 1 : index];

    if (letter === undefined || (!escaped && (letter === "-" || letter === "]"))) {
        return undefined;
    }

    return [letter, index + (escaped ? 2 : 1)];
}

function readClass(letters: readonly string[], start: number): ClassReading | undefined {
    const negated: boolean = letters[start + 1] === "^";
    const ranges: string[] = [];

    let index: number = start + (negated ? 2 : 1);

    while (letters[index] !== "]" || ranges.length === 0) {
        const low = readLetter(letters, index);

        if (low === undefined) {
            return undefined;
        }

        const high = letters[low[1]] === "-" ? readLetter(letters, low[1] + 1) : low;

        if (high === undefined) {
            return undefined;
        }

        // A reversed range matches nothing, but it is no mistake to the server.
        ranges.push(low[0] <= high[0] ? `${escapeMember(low[0])}-${escapeMember(high[0])}` : "");
        index = high[1];
    }

    const present: string = ranges.join("");

    if (present === "") {
        return {source: negated ? "[^]" : "[]", end: index};
    }

    return {source: `[${negated ? "^" : ""}${present}]`, end: index};
}

/** Turns one segment into an expression, or undefined where its syntax is wrong. */
function compileSegment(segment: string): RegExp | undefined {
    const letters: readonly string[] = [...segment];

    let source = "";

    for (let index = 0; index < letters.length; index++) {
        const letter: string = letters[index] ?? "";

        if (letter === "*") {
            source += "[^]*";
        } else if (letter === "?") {
            source += "[^]";
        } else if (letter === "[") {
            const reading: ClassReading | undefined = readClass(letters, index);

            if (reading === undefined) {
                return undefined;
            }

            source += reading.source;
            index = reading.end;
        } else if (letter === "\\") {
            index++;

            const escaped: string | undefined = letters[index];

            if (escaped === undefined) {
                return undefined;
            }

            source += escapeText(escaped);
        } else {
            source += escapeText(letter);
        }
    }

    return new RegExp(`^${source}$`, "u");
}

/** Whether a pattern is relative and each of its segments can match something. */
export function isPattern(pattern: string): boolean {
    return !pattern.includes("\0") && pattern.split("/").every(segment => segment !== ""
        && segment !== "."
        && segment !== ".."
        && compileSegment(segment) !== undefined);
}

/** Whether a pattern covers a path. An empty one covers every path. */
export function matchPath(pattern: string, path: string): boolean {
    if (pattern === "") {
        return true;
    }

    const parts: readonly string[] = pattern.split("/");
    const names: readonly string[] = path.split("/");
    const tests: readonly (RegExp | undefined)[] = parts.map(compileSegment);

    let part = 0;
    let index = 0;
    let resume = -1;
    let consumed = 0;

    while (index < names.length) {
        if (parts[part] === "**") {
            resume = part;
            consumed = index;
            part++;
        } else if (tests[part]?.test(names[index] ?? "") === true) {
            part++;
            index++;
        } else if (resume < 0) {
            return false;
        } else {
            consumed++;
            part = resume + 1;
            index = consumed;
        }
    }

    while (parts[part] === "**") {
        part++;
    }

    return part === parts.length;
}

interface Patterned {
    readonly pattern: string;
}

/** The rule that decides a path, which is the last one that matches. */
export function findDecisive<Rule extends Patterned>(rules: readonly Rule[], path: string): Rule | undefined {
    return rules.findLast(rule => rule.pattern !== "" && matchPath(rule.pattern, path));
}
