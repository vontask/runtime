import {afterEach, beforeEach, describe, expect, it, vi} from "vitest";

import type {Schema} from "@/api/client";
import {
    acceptSave,
    buildWrite,
    detectEnding,
    editDraft,
    isDirty,
    keepText,
    openDraft,
    raiseConflict,
    restoreLines,
    showLines,
} from "@/features/sessions/file-draft";
import {sortEntries} from "@/features/sessions/file-list";
import {
    buildAddress,
    checkArchive,
    checkName,
    cleanFolder,
    listCrumbs,
    splitPath,
    writeSearch,
} from "@/features/sessions/file-path";
import {createQueue, type UploadItem, type UploadQueue} from "@/features/sessions/file-upload";

const original = {content: "one", digest: "d1"};
const other = {content: "two", digest: "d2"};

describe("a draft", () => {
    const mine = editDraft(openDraft(original), "mine");

    it("replaces only the version it was based on", () => {
        expect(isDirty(openDraft(original))).toBe(false);
        expect(isDirty(mine)).toBe(true);
        expect(buildWrite(mine)).toEqual({content: "mine", expected: "d1"});
    });

    it("keeps the text through a conflict, and then replaces exactly the version that was shown", () => {
        const conflicted = raiseConflict(mine, other);

        expect(conflicted).toMatchObject({text: "mine", rival: {version: other}});
        expect(isDirty(conflicted)).toBe(true);

        const kept = keepText(editDraft(conflicted, "mine and two"));

        expect(buildWrite(kept)).toEqual({content: "mine and two", expected: "d2"});

        // A third change is a conflict again.
        expect(raiseConflict(kept, {content: "three", digest: "d3"}).text).toBe("mine and two");
    });

    it("creates the file again after somebody deleted it, without replacing a new one", () => {
        const kept = keepText(raiseConflict(mine, undefined));

        expect(isDirty(kept)).toBe(true);
        expect(buildWrite(kept)).toEqual({content: "mine"});
    });

    it("recognises its own text after an answer was lost", () => {
        const resolved = raiseConflict(mine, {content: "mine", digest: "d4"});

        expect(resolved.rival).toBeUndefined();
        expect(isDirty(resolved)).toBe(false);
        expect(buildWrite(editDraft(resolved, "more")).expected).toBe("d4");
    });

    it("keeps what was typed while it was being saved", () => {
        const saved = acceptSave(editDraft(mine, "mine, and more"), {content: "mine", digest: "d5"});

        expect(saved.text).toBe("mine, and more");
        expect(isDirty(saved)).toBe(true);
    });
});

it.each([
    ["a\nb\n", "\n"],
    ["a\r\nb\r\n", "\r\n"],
    ["a\r\nb\n", "mixed"],
    ["a\rb", "mixed"],
] as const)("returns %j with its own line endings", (content, ending) => {
    expect(detectEnding(content)).toBe(ending);
    expect(restoreLines(showLines(content, ending), ending)).toBe(content);
});

it("reads and builds paths", () => {
    expect(splitPath("a/b/c.txt")).toEqual({folder: "a/b", name: "c.txt"});
    expect(splitPath("c.txt")).toEqual({folder: "", name: "c.txt"});
    expect(listCrumbs("a/b").map(crumb => crumb.path)).toEqual(["a", "a/b"]);
    expect(cleanFolder(" /plugins/ ")).toBe("plugins");
    expect(checkName("a/b")).toBeDefined();
    expect(checkName("..")).toBeDefined();
    expect(checkName("a b.txt")).toBeUndefined();
    expect([checkArchive("w.tar.gz"), checkArchive("w.tar")]).toEqual([true, false]);
    expect(buildAddress("w", "i", {path: "a&b=c#d.txt"})).toMatch(/content\?path=a%26b%3Dc%23d\.txt$/);
    expect(buildAddress("w", "i", {path: "l.dat", volume: "world"})).toMatch(/content\?path=l\.dat&volume=world$/);
    expect(writeSearch({path: "", volume: undefined})).toEqual({});

    expect(writeSearch({path: "region", volume: "world"}, "r.0.mca"))
        .toEqual({volume: "world", path: "region", file: "r.0.mca"});
});

function entry(name: string, extra: Partial<Schema<"FileEntry">> = {}): Schema<"FileEntry"> {
    return {
        name,
        kind: "file",
        size: 1,
        modifiedAt: "2026-12-01T00:00:00Z",
        executable: false,
        managed: false,
        drifted: false,
        rendered: false,
        ...extra,
    };
}

it("lists folders first, and numbers in their order", () => {
    const names = sortEntries([entry("b10"), entry("b9"), entry("z", {kind: "folder"})]).map(item => item.name);

    expect(names).toEqual(["z", "b9", "b10"]);
});

describe("createQueue", () => {
    let requests: FakeRequest[];
    let queue: UploadQueue;

    const stored = vi.fn();

    class FakeRequest {
        public readonly upload: {onprogress?: (event: {loaded: number}) => void} = {};

        public onload: () => void = () => undefined;

        public onabort: () => void = () => undefined;

        public onloadend: () => void = () => undefined;

        public address = "";

        public status = 0;

        public responseText = "";

        public open(_: string, address: string): void {
            this.address = address;
        }

        public setRequestHeader(): void {
            // The queue sets one fixed header.
        }

        public send(): void {
            requests.push(this);
        }

        public abort(): void {
            this.onabort();
            this.onloadend();
        }

        public finish(status: number, body: unknown): void {
            this.status = status;
            this.responseText = JSON.stringify(body);
            this.onload();
            this.onloadend();
        }
    }

    function stages(): UploadItem["stage"][] {
        return queue.read().map(item => item.stage);
    }

    beforeEach(() => {
        requests = [];
        stored.mockReset();
        vi.stubGlobal("XMLHttpRequest", FakeRequest);

        queue = createQueue("w", "i", stored);
    });

    afterEach(() => vi.unstubAllGlobals());

    it("sends one file at a time, reports progress, and cancels", async () => {
        const files = [new File(["12345678"], "a.bin"), new File(["1"], "b.bin")];

        queue.add({path: "maps", volume: "world"}, files, new Map());

        await vi.waitFor(() => expect(requests).toHaveLength(1));

        const address = new URL(requests[0]!.address, "http://runtime.test");

        expect(Object.fromEntries(address.searchParams)).toMatchObject({
            path: "maps/a.bin",
            volume: "world",
            replace: "false",
            managed: "false",
            digest: "ef797c8118f02dfb649607dd5d3f8c7623048c9c063d532cc95c5ed7a898a64f",
        });

        requests[0]!.upload.onprogress?.({loaded: 4});

        expect(queue.read()[0]).toMatchObject({stage: "sending", done: 4});
        expect(stages()[1]).toBe("waiting");

        queue.cancel(queue.read()[0]!.key);

        await vi.waitFor(() => expect(requests).toHaveLength(2));

        requests[1]!.finish(200, {changed: 1});

        await vi.waitFor(() => expect(stages()).toEqual(["cancelled", "done"]));
        expect(stored).toHaveBeenCalledOnce();
    });

    it("sends nothing over an existing or managed file until somebody agrees", async () => {
        const entries = new Map([
            ["notes.txt", entry("notes.txt")],
            ["server.yaml", entry("server.yaml", {managed: true})],
        ]);

        queue.add({path: ""}, [new File(["1"], "notes.txt"), new File(["2"], "server.yaml")], entries);

        expect(queue.read().map(item => (item.error as {code: string}).code)).toEqual(["file_exists", "path_managed"]);
        expect(requests).toHaveLength(0);

        queue.retry(queue.read()[0]!.key, {replace: true});

        await vi.waitFor(() => expect(requests).toHaveLength(1));
        expect(requests[0]!.address).toContain("replace=true&managed=false");
    });
});
