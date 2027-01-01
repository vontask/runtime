import {api, ApiError, unwrap} from "@/api/client";
import type {AuditFilter, Chain} from "@/api/queries";

export interface ExportSummary {
    /** Whether the file proves that nothing in its range is missing. */
    readonly complete: boolean;
    /** The last sequence the file covers, from which a later export can continue. */
    readonly through: number;
}

export interface AuditExport extends ExportSummary {
    readonly file: Blob;
}

function readLine(line: string | undefined): Readonly<Record<string, unknown>> {
    try {
        return JSON.parse(line ?? "") as Record<string, unknown>;
    } catch {
        return {};
    }
}

/** A file ends with a signed trailer. Without one the transfer was cut short, and the file must not be kept. */
export function inspectExport(head: string, tail: string): ExportSummary {
    const header = readLine(head.split("\n", 1)[0]);
    const trailer = readLine(tail.trimEnd().split("\n").at(-1));

    if (header["type"] !== "header" || trailer["type"] !== "trailer") {
        throw new ApiError("export_incomplete", "The export was cut short, so it was not saved. Try again.", 200);
    }

    return {complete: header["complete"] === true, through: Number(header["through"])};
}

const EDGE = 65_536;

export async function fetchExport(chain: Chain, filter: AuditFilter, after: number | undefined): Promise<AuditExport> {
    const position = after === undefined ? {} : {after};
    const {scopeId: _scope, groupId: _group, instanceId: _instance, environmentId: _environment, ...general} = filter;

    const file: Blob = chain === undefined
        ? await unwrap(api.POST("/audit/export", {params: {query: {...general, ...position}}, parseAs: "blob"}))
        : await unwrap(api.POST("/workspaces/{workspaceId}/audit/export", {
            params: {path: {workspaceId: chain}, query: {...filter, ...position}},
            parseAs: "blob",
        }));

    const [head, tail] = await Promise.all([file.slice(0, EDGE).text(), file.slice(-EDGE).text()]);

    return {file, ...inspectExport(head, tail)};
}

export function saveFile(file: Blob, name: string): void {
    const address: string = URL.createObjectURL(file);
    const link: HTMLAnchorElement = document.createElement("a");

    link.href = address;
    link.download = name;

    link.click();

    // Some browsers read the address only after the click has been handled.
    setTimeout(() => URL.revokeObjectURL(address), 60_000);
}
