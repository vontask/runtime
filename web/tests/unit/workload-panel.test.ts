import {describe, expect, it} from "vitest";

import {readDrafts, writeDrafts} from "@/features/configuration/workload-drafts";

describe("panel compatibility", () => {
    it.each([
        [{}, "inherit"], [{panelVariables: true}, "supplied"], [{panelVariables: false}, "absent"],
    ] as const)("keeps %j as it is", (layer, mode) => {
        const drafts = readDrafts(layer, {});

        expect(drafts.panelVariables).toBe(mode);
        expect(writeDrafts(layer, drafts, {}).layer).toEqual(layer);
    });

    it("returns to the inherited choice", () => {
        const layer = {image: "a", panelVariables: true};
        const drafts = {...readDrafts(layer, {}), panelVariables: "inherit" as const};

        expect(writeDrafts(layer, drafts, {}).layer).toEqual({image: "a"});
    });
});
