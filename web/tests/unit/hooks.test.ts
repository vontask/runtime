import {describe, expect, it} from "vitest";

import {describeHook} from "@/features/fleet/event-list";
import {readSelection} from "@/features/hooks/hook-text";

describe("choosing change hooks", () => {
    it("sends names only when hooks are chosen by name", () => {
        expect(readSelection({select: "pending", names: "tide"})).toEqual({select: "pending"});

        expect(readSelection({select: "named", names: " tide, permissions  economy "}))
            .toEqual({select: "named", names: ["tide", "permissions", "economy"]});
    });

    it("sends nothing while no hook is named", () => {
        expect(readSelection({select: "named", names: " , "})).toBeUndefined();
    });
});

describe("a finished change hook", () => {
    it("is described with the name of its rule", () => {
        const passage = {
            phase: "change", rule: "tide", kind: "console", state: "succeeded", try: 1, milliseconds: 1500,
        } as const;

        expect(describeHook(passage)).toBe("Succeeded after 1.5 s (hook tide, console line)");
    });
});
