import {describe, expect, it} from "vitest";

import {readSearch} from "@/features/monitoring/monitoring-search";

const applications = [
    {id: "1", name: "Arena"},
    {id: "2", name: "Arena lobby"},
    {id: "3", name: "Image resizer"},
];

describe("readSearch", () => {
    it("asks for everything without text", () => {
        expect(readSearch("", applications)).toMatchObject({applications: [], unclear: false});
    });

    it("prefers the application with exactly this name", () => {
        expect(readSearch("arena", applications)).toMatchObject({applications: [{id: "1"}], unclear: false});
    });

    it("reads a name of several words beside a label and a provider", () => {
        expect(readSearch("image region=asia Docker res", applications)).toMatchObject({
            applications: [{id: "3"}], unclear: false,
        });

        expect(readSearch("image resizer region=asia Docker", applications)).toMatchObject({
            applications: [{id: "3"}], label: "region=asia", provider: "docker", unclear: false,
        });
    });

    it("does not guess between several applications, or when there is none", () => {
        expect(readSearch("are", applications)).toMatchObject({applications: [{id: "1"}, {id: "2"}], unclear: true});
        expect(readSearch("tournament", applications)).toMatchObject({applications: [], unclear: true});
    });
});
