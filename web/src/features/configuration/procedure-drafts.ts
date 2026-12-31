import type {Schema} from "@/api/client";

import type {Written} from "./workload-drafts";
import {isFields, mergeFields, type Fields} from "./workload-layers";
import {
    parseCores,
    parsePeriod,
    parseSize,
    readText,
    writeCores,
    writePeriod,
    writeSize,
    type Parsed,
} from "./workload-values";

/*
 * What the form holds about the programs that install and upgrade an application, and about how it stops. A layer
 * keeps only what differs from the layers above it.
 */

export type ProcedureName = "install" | "upgrade";

export type ProcedureMode = "inherit" | "none" | "custom";

export interface ProcedureDraft {
    readonly mode: ProcedureMode;
    /** Empty text uses the image of the application. */
    readonly image: string;
    /** Empty text uses `/bin/sh` with a script. */
    readonly command: string;
    readonly script: string;
    /** Numeric user or user:group. Empty text keeps the inherited user. */
    readonly user: string;
    /** One variable on each line, as in `NAME=value`. */
    readonly environment: string;
    /** Empty text uses the default time limit. */
    readonly period: string;
    readonly memory: string;
    readonly cpu: string;
    readonly disk: string;
    readonly repeatable: boolean;
}

/** The parts of a workload that a section is written from. */
export interface Surroundings {
    readonly stored: unknown;
    readonly inherited: unknown;
    /** The rest of the workload as this layer leaves it. */
    readonly workload: Fields;
}

export const DEFAULT_TIMEOUT = 1800;

const LONGEST_TIMEOUT = 86_400;
const LARGEST_SCRIPT = 64 * 1024;
const LEAST_MEMORY = 6 * 1024 ** 2;
const LONGEST_USER = 2_147_483_647;
const LEAST_CPU = 10;

function readString(value: unknown): string {
    return value === undefined || value === null ? "" : typeof value === "string" ? value : JSON.stringify(value);
}

/** Joins arguments so that reading them again gives the same list. */
export function writeCommand(value: unknown): string {
    if (!Array.isArray(value)) {
        return "";
    }

    return value
        .filter((item): item is string => typeof item === "string")
        .map(quoteArgument)
        .join(" ");
}

function quoteArgument(argument: string): string {
    if (argument !== "" && /^[A-Za-z0-9_@%+=,:./-]+$/.test(argument)) {
        return argument;
    }

    return `'${argument.replaceAll("'", "'\\''")}'`;
}

/** Splits a command into arguments, or says which quote is still open. */
export function parseCommand(text: string): readonly string[] | string {
    const args: string[] = [];

    let current = "";
    let quoted: "'" | "\"" | undefined;
    let started = false;

    for (let index = 0; index < text.length; index++) {
        const character: string = text.charAt(index);

        if (quoted === "'") {
            if (character === "'") {
                quoted = undefined;
            } else {
                current += character;
            }

            continue;
        }

        if (quoted === "\"") {
            if (character === "\"") {
                quoted = undefined;
            } else if (character === "\\" && index + 1 < text.length) {
                index++;
                current += text[index];
            } else {
                current += character;
            }

            continue;
        }

        if (character === "'" || character === "\"") {
            quoted = character;
            started = true;
        } else if (character === "\\" && index + 1 < text.length) {
            index++;
            current += text[index];
            started = true;
        } else if (/\s/.test(character)) {
            if (started) {
                args.push(current);
                current = "";
                started = false;
            }
        } else {
            current += character;
            started = true;
        }
    }

    if (quoted !== undefined) {
        return "Close the quote in the command.";
    }

    if (started) {
        args.push(current);
    }

    return args;
}

function validUser(user: string): boolean {
    const parts: readonly string[] = user.split(":");

    return parts.length <= 2
        && parts.every(part => /^\d+$/.test(part) && Number(part) <= LONGEST_USER);
}

function sameCommand(former: unknown, command: readonly string[]): boolean {
    return Array.isArray(former)
        && former.length === command.length
        && former.every((item, index) => item === command[index]);
}

function readFields(value: unknown): Fields {
    return isFields(value) ? value : {};
}

/** A line can hold neither a line break nor anything other than text, so such a variable is left as it is. */
function fitsLine(value: unknown): value is string {
    return typeof value === "string" && !/[\r\n]/.test(value);
}

/** Names the variables that only the JSON view can show. */
export function listHidden(procedure: unknown): readonly string[] {
    return Object.entries(readFields(readFields(procedure)["environment"]))
        .filter(([, value]) => !fitsLine(value))
        .map(([name]) => name);
}

export function readProcedure(value: unknown, inherited: unknown): ProcedureDraft {
    const procedure: Fields = mergeFields(inherited, readFields(value));
    const {image, command, script, user, environment, timeoutSeconds, limits, repeatable} = procedure;
    const {memoryBytes, cpuMillis, diskBytes} = readFields(limits);
    const removed: ProcedureMode = isFields(inherited) ? "none" : "inherit";

    return {
        mode: value === undefined ? "inherit" : value === null ? removed : "custom",
        image: readString(image),
        command: writeCommand(command),
        script: readString(script),
        user: readString(user),
        environment: Object.entries(readFields(environment))
            .filter(([, text]) => fitsLine(text))
            .map(([name, text]) => `${name}=${String(text)}`)
            .join("\n"),
        period: timeoutSeconds === 0 ? "" : readText(timeoutSeconds, writePeriod),
        memory: memoryBytes === 0 ? "" : readText(memoryBytes, writeSize),
        cpu: cpuMillis === 0 ? "" : readText(cpuMillis, writeCores),
        disk: diskBytes === 0 ? "" : readText(diskBytes, writeSize),
        repeatable: repeatable === true,
    };
}

/** What a layer says itself. A removed object counts as the removal of each of its fields. */
function readOwn(stored: unknown, base: Fields): Fields {
    return stored === null
        ? Object.fromEntries(Object.keys(base).map(name => [name, null]))
        : readFields(stored);
}

/** Writes the fields that somebody set so that a layer repeats nothing it inherits. Undefined clears a field. */
function writeFields(changes: Fields, stored: unknown, inherited: unknown): Fields {
    const base: Fields = readFields(inherited);
    const own: Fields = readOwn(stored, base);
    const values = new Map<string, unknown>(Object.entries(own));

    for (const [name, value] of Object.entries(changes)) {
        const former: unknown = base[name];

        if (value === undefined && (former === undefined || former === null)) {
            values.delete(name);
        } else if (value === undefined) {
            values.set(name, null);
        } else if (value !== former || typeof own[name] === typeof value) {
            values.set(name, value);
        } else {
            values.delete(name);
        }
    }

    return Object.fromEntries(values);
}

/** Reads the lines into variables, or says which line is wrong. */
function parseEnvironment(text: string): ReadonlyMap<string, string> | string {
    const variables = new Map<string, string>();

    for (const line of text.split(/\r?\n/)) {
        const position: number = line.indexOf("=");
        const name: string = line.slice(0, position).trim();

        if (line.trim() === "") {
            continue;
        }

        if (position < 0 || name === "") {
            return `Write each variable as NAME=value. This line is different: ${line.trim()}`;
        }

        if (variables.has(name)) {
            return `The variable ${name} appears twice.`;
        }

        variables.set(name, line.slice(position + 1));
    }

    return variables;
}

/** Undefined for empty text, which leaves a field unset. */
function parseOptional(text: string, parse: (text: string) => Parsed): Parsed | undefined {
    return text.trim() === "" ? undefined : parse(text);
}

export function writeProcedure(name: ProcedureName, draft: ProcedureDraft, surroundings: Surroundings): Written {
    if (draft.mode !== "custom") {
        return {value: draft.mode === "none" ? null : undefined, problems: {}};
    }

    const {stored, inherited, workload} = surroundings;
    const base: Fields = readFields(inherited);
    const own: Fields = readFields(stored);
    const problems: Record<string, string> = {};

    const command = parseCommand(draft.command);
    const user: string | undefined = draft.user.trim() === "" ? undefined : draft.user.trim();
    const environment = parseEnvironment(draft.environment);
    const period = parseOptional(draft.period, parsePeriod);
    const memory = parseOptional(draft.memory, parseSize);
    const cpu = parseOptional(draft.cpu, parseCores);
    const disk = parseOptional(draft.disk, parseSize);

    if (/\s/.test(draft.image.trim())) {
        problems["image"] = "An image name cannot contain spaces.";
    }

    if (typeof command === "string") {
        problems["command"] = command;
    }

    if (user !== undefined && !validUser(user)) {
        problems["user"] = "Enter a numeric user, or a user and group joined by a colon, such as 1000 or 1000:1000.";
    }

    if (typeof environment === "string") {
        problems["environment"] = environment;
    }

    if (typeof period === "string") {
        problems["period"] = period;
    } else if (period === 0 || (period ?? 0) > LONGEST_TIMEOUT) {
        problems["period"] = "Enter a time of up to 24 h.";
    }

    if (typeof memory === "string") {
        problems["memory"] = memory;
    } else if (memory !== undefined && memory < LEAST_MEMORY) {
        problems["memory"] = "The smallest possible limit is 6 MiB.";
    }

    if (typeof cpu === "string") {
        problems["cpu"] = cpu;
    } else if (cpu !== undefined && cpu < LEAST_CPU) {
        problems["cpu"] = "The smallest possible limit is 0.01 cores.";
    }

    if (name === "install" && (typeof disk === "string" || disk === 0)) {
        problems["disk"] = disk === 0 ? "Enter more than zero, or leave it empty." : String(disk);
    }

    const {environment: former} = base;
    const earlier: Fields = mergeFields(former, readOwn(own["environment"], readFields(former)));
    const lines: ReadonlyMap<string, string> = typeof environment === "string" ? new Map() : environment;
    const dropped: readonly string[] = Object.keys(earlier).filter(key => fitsLine(earlier[key]) && !lines.has(key));

    const variables: Fields = writeFields(
        Object.fromEntries([...dropped.map(key => [key, undefined] as const), ...lines]),
        own["environment"],
        former,
    );

    const limits: Fields = writeFields(
        {memoryBytes: memory, cpuMillis: cpu, ...(name === "install" ? {diskBytes: disk} : {})},
        own["limits"],
        base["limits"],
    );

    const {environment: _environment, limits: _limits, ...others} = own;
    const formerCommand: unknown = base["command"];

    const commandValue: unknown = typeof command === "string"
        ? undefined
        : sameCommand(formerCommand, command)
            ? formerCommand
            : command.length === 0
                ? undefined
                : command;

    const value: Fields = {
        ...writeFields({
            image: draft.image.trim() === "" ? undefined : draft.image.trim(),
            command: commandValue,
            script: draft.script.trim() === "" ? undefined : draft.script,
            user,
            timeoutSeconds: period,
            ...(name === "upgrade" ? {repeatable: draft.repeatable ? true : undefined} : {}),
        }, others, base),
        ...(Object.keys(variables).length > 0 ? {environment: variables} : {}),
        ...(Object.keys(limits).length > 0 ? {limits} : {}),
    };

    const merged = mergeFields(base, value);
    const vacant: boolean = !Array.isArray(merged["command"]) || merged["command"].length === 0;

    if (merged["script"] === undefined && vacant) {
        problems["script"] = "Enter the script that it runs.";
    } else if (new TextEncoder().encode(draft.script).length > LARGEST_SCRIPT || draft.script.includes("\0")) {
        problems["script"] = "A script can have up to 64 KiB of text.";
    } else if (merged["mount"] === undefined && workload["mount"] === undefined) {
        problems["script"] = "The application has no directory for its files yet. Set mount in the JSON view first.";
    }

    return {value: isFields(inherited) && Object.keys(value).length === 0 ? undefined : value, problems};
}

export type StopMode = "inherit" | "default" | "signal" | "input";

export interface StopDraft {
    readonly mode: StopMode;
    readonly signal: string;
    readonly input: string;
}

const LONGEST_INPUT = 1000;

export function readStop(value: unknown, inherited: unknown): StopDraft {
    const stop: Fields = mergeFields(inherited, readFields(value));
    const signal: string = readString(stop["signal"]);
    const input: string = readString(stop["input"]);
    const removed: StopMode = isFields(inherited) ? "default" : "inherit";
    const chosen: StopMode = input !== "" ? "input" : signal !== "" ? "signal" : removed;

    return {mode: value === undefined ? "inherit" : value === null ? removed : chosen, signal, input};
}

export function writeStop({mode, signal, input}: StopDraft, inherited: unknown): Written {
    const base: Fields = readFields(inherited);

    if (mode === "inherit" || mode === "default") {
        return {value: mode === "default" ? null : undefined, problems: {}};
    }

    if (mode === "signal") {
        const name: string = signal.trim().toUpperCase();
        const known: boolean = /^SIG[A-Z][A-Z0-9]{1,9}$/.test(name);

        return {
            value: {signal: name, ...(base["input"] === undefined ? {} : {input: null})},
            problems: known ? {} : {signal: "Enter the name of a signal, such as SIGINT."},
        };
    }

    // eslint-disable-next-line no-control-regex -- The server refuses control characters.
    const valid: boolean = input.trim() !== "" && input.length <= LONGEST_INPUT && !/[\0-\x1f\x7f]/.test(input);

    return {
        value: {input, ...(base["signal"] === undefined ? {} : {signal: null})},
        problems: valid ? {} : {input: "Enter one line of up to 1000 characters, such as stop."},
    };
}

const LONGEST_WAIT = 86_400;

/** Empty text inherits the time to stop. */
export function writeWait(draft: string): Written {
    const seconds: Parsed | undefined = parseOptional(draft, parsePeriod);

    if (typeof seconds === "string") {
        return {value: undefined, problems: {wait: seconds}};
    }

    return {
        value: seconds,
        problems: seconds !== undefined && seconds > LONGEST_WAIT ? {wait: "Enter a time of up to 24 h."} : {},
    };
}

/** Says how an application is asked to stop. */
export function describeStop(value: unknown): string {
    const {signal, input} = readFields(value) as Schema<"StopRequest">;

    if (input !== undefined && input !== "") {
        return `The console command ${input}`;
    }

    return signal === undefined || signal === "" ? "The stop signal of its image" : `The signal ${signal}`;
}

/** Says in a few words what a procedure runs and where. */
export function describeProcedure(value: unknown): string {
    const {script = "", image = ""} = readFields(value) as Schema<"Procedure">;
    const lines: number = script.trimEnd().split("\n").length;
    const program: string = script === "" ? "A command" : `A script of ${lines} ${lines === 1 ? "line" : "lines"}`;

    return `${program} in ${image === "" ? "the image of the application" : image}`;
}
