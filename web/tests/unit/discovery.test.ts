// @vitest-environment node
import {describe, expect, it} from "vitest";

import {buildTree, type ScopeNode} from "@/api/access";
import {
    canPreview,
    countOthers,
    explainAdoption,
    explainWithheld,
    findShared,
    isImportable,
    listFileActions,
    readFileView,
    type FoundFile,
} from "@/features/discovery/file-text";

import {scopes} from "./build";

function file(changes: Partial<FoundFile> = {}): FoundFile {
    return {
        applicationId: "north",
        environmentId: "production",
        instanceId: "i1",
        path: "plugins/kits.yml",
        state: "candidate",
        content: true,
        digest: "sha256:1",
        ...changes,
    } as FoundFile;
}

const anyone = (): boolean => true;

describe("a discovered file", () => {
    it("can be imported with its text, or with a digest that names an asset", () => {
        expect(isImportable(file())).toBe(true);
        expect(isImportable(file({content: false, withheld: "binary"}))).toBe(true);
        expect(isImportable(file({content: false, withheld: "too_large"}))).toBe(true);
        expect(isImportable(file({content: false}))).toBe(false);

        // While the agent uploads it, another import would change nothing.
        expect(isImportable(file({content: false, withheld: "binary", upload: {state: "wanted"}}))).toBe(false);
        expect(isImportable(file({content: false, withheld: "binary", upload: {state: "stored"}}))).toBe(true);
        expect(isImportable(file({content: false, withheld: "binary", upload: {state: "failed"}}))).toBe(true);
        expect(isImportable(file({state: "dismissed"}))).toBe(false);
    });

    it("stays where it is when its kind never belongs into configuration", () => {
        for (const withheld of ["credentials", "log", "database", "session", "world"] as const) {
            expect(isImportable(file({content: true, withheld}))).toBe(false);
        }
    });

    it("explains missing content, and content that expired", () => {
        expect(explainWithheld(file())).toBeUndefined();
        expect(explainWithheld(file({content: false}))).toContain("expired");
        expect(explainWithheld(file({content: false, withheld: "credentials"}))).toContain("never left the machine");
    });

    it("offers only what the reader may do", () => {
        expect(listFileActions(file(), anyone)).toEqual(["import", "dismiss"]);
        expect(listFileActions(file(), permission => permission === "config.write")).toEqual(["dismiss"]);
        expect(listFileActions(file(), permission => permission === "config.read")).toEqual([]);
        expect(listFileActions(file({state: "dismissed"}), anyone)).toEqual(["return"]);
        expect(listFileActions(file({state: "managed"}), anyone)).toEqual([]);
    });

    it("shows its text only with access to files of that instance", () => {
        expect(canPreview(file(), anyone)).toBe(true);
        expect(canPreview(file({content: false}), anyone)).toBe(false);

        expect(canPreview(file(), (permission, place) => permission === "config.read"
            || (permission === "file.read" && place.instanceId === "i2"))).toBe(false);
    });

    it("ignores an unknown filter in the address", () => {
        expect(readFileView("dismissed")).toBe("dismissed");
        expect(readFileView("constructor")).toBe("candidate");
    });
});

describe("an automatic import", () => {
    it("says why a file is held back, and nothing where no policy asks for it", () => {
        expect(explainAdoption(file())).toBeUndefined();

        expect(explainAdoption(file({adoption: {state: "held", message: "Somebody has to choose one."}})))
            .toMatch(/held back\. Somebody has to choose one\.$/u);

        expect(explainAdoption(file({adoption: {state: "published"}}))).toMatch(/automatically\.$/u);
    });
});

describe("the destination of an import", () => {
    const {root} = buildTree(scopes);

    const find = (id: string, node: ScopeNode | undefined = root): ScopeNode | undefined => node?.scope.id === id
        ? node
        : node?.children.map(child => find(id, child)).find(found => found !== undefined);

    const names = (...ids: readonly string[]): readonly string[] =>
        findShared(ids.map(id => find(id))).map(({scope}) => scope.id);

    it("is a scope that all files share", () => {
        expect(names("north")).toEqual(["root", "games", "survival", "north"]);
        expect(names("north", "arena")).toEqual(["root", "games"]);
        expect(names("north", "web")).toEqual(["root"]);
    });

    it("is unknown when an application is not visible", () => {
        expect(names("north", "hidden")).toEqual([]);
        expect(names()).toEqual([]);
    });

    it("counts the applications that receive the files without holding them", () => {
        expect(countOthers(find("north"), new Set(["north"]))).toBe(0);
        expect(countOthers(find("games"), new Set(["north"]))).toBe(1);
        expect(countOthers(root ?? undefined, new Set(["north"]))).toBe(2);
    });
});
