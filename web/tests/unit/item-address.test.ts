import {describe, expect, it} from "vitest";

import {parseKey, readPlace, writeFolder, writeItem} from "@/features/configuration/item-address";

describe("item addresses", () => {
    it("shares the address of a file with the live files of an instance", () => {
        const address = writeItem("file:config/server.yaml", "file");

        expect(address).toEqual({path: "config", file: "server.yaml", item: undefined});
        expect(readPlace(address)).toEqual({key: "file:config/server.yaml", folder: "config"});
    });

    it("leaves out the folder of a file at the top", () => {
        expect(writeItem("file:server.properties", "file"))
            .toEqual({path: undefined, file: "server.properties", item: undefined});
    });

    it("names what is not a file by its key in both styles", () => {
        const address = {path: undefined, file: undefined, item: "variable:REGION"};

        expect(writeItem("variable:REGION", "file")).toEqual(address);
        expect(writeItem("variable:REGION", "item")).toEqual(address);
    });

    it("still reads the addresses that existed before folders had one", () => {
        expect(readPlace({item: "file:config/server.yaml"}).key).toBe("file:config/server.yaml");
    });

    it("closes the open file when a folder opens", () => {
        expect(writeFolder("config")).toEqual({path: "config", file: undefined, item: undefined});
        expect(readPlace(writeFolder(""))).toEqual({key: undefined, folder: ""});
    });

    it("keeps everything after the first colon of a key", () => {
        expect(parseKey("file:notes/a:b.txt")).toEqual({kind: "file", path: "notes/a:b.txt"});
    });
});
