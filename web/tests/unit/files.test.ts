// @vitest-environment node
import {describe, expect, it} from "vitest";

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
    resumeDraft,
    showLines,
} from "@/features/sessions/file-draft";
import {sortEntries} from "@/features/sessions/file-list";
import {
    buildAddress,
    checkArchive,
    checkFetchURL,
    checkName,
    cleanFolder,
    formatMode,
    listCrumbs,
    parseMode,
    splitPath,
    writeSearch,
} from "@/features/sessions/file-path";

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

    it("takes up unsaved text against what the machine holds by then", () => {
        expect(resumeDraft(mine, {content: mine.base!.content, digest: mine.base!.digest})).toBe(mine);
        expect(resumeDraft(mine, other)).toMatchObject({text: "mine", rival: {version: other}});

        // Without unsaved text there is nothing to keep.
        expect(resumeDraft(openDraft(mine.base!), other)).toEqual(openDraft(other));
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
    expect([formatMode(0o644), formatMode(0o755), formatMode(0)]).toEqual(["644", "755", "000"]);
    expect([parseMode("644"), parseMode("755"), parseMode(" 600 ")]).toEqual([0o644, 0o755, 0o600]);

    expect([parseMode("888"), parseMode("64"), parseMode("0644"), parseMode("abc")])
        .toEqual([undefined, undefined, undefined, undefined]);

    expect([checkArchive("w.tar.gz"), checkArchive("w.tar")]).toEqual([true, false]);
    expect(checkFetchURL("https://example.com/file.jar")).toBeUndefined();
    expect(checkFetchURL("http://example.com:8080/a?b=c")).toBeUndefined();
    expect(checkFetchURL("")).toBeDefined();
    expect(checkFetchURL("file:///etc/passwd")).toBe("Only HTTP and HTTPS addresses can be fetched.");
    expect(checkFetchURL("data:text/plain,hello")).toBe("Only HTTP and HTTPS addresses can be fetched.");
    expect(checkFetchURL("http://user:pass@example.com/file")).toBe("The address must not contain a user or password.");
    expect(checkFetchURL("not a url")).toBe("Enter a complete HTTP or HTTPS address.");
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
        mode: 0o644,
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
