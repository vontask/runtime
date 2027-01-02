import {expect, it} from "vitest";

import {describeAudit} from "@/features/history/audit-text";
import {readDestination} from "@/features/identity/entry";

it("describes audit actions, including ones added later", () => {
    expect(describeAudit({action: "secret.rotated", details: {name: "db", version: 3}}))
        .toEqual({title: "Rotated secret", subject: "db", detail: "v3"});

    expect(describeAudit({action: "session.deleted"}).title).toBe("Signed out");
    expect(describeAudit({action: "asset.pinned"})).toEqual({title: "Pinned asset", subject: undefined});
    expect(describeAudit({action: "restart"}).title).toBe("Restart");
});

it.each([
    ["/tidewater/changes?env=production", "/tidewater/changes?env=production"],
    [undefined, "/"],
    ["https://evil.example/", "/"],
    ["//evil.example/path", "/"],
    ["/\\evil.example", "/"],
    ["javascript:alert(1)", "/"],
])("returns to %s only on this origin", (next, expected) => {
    expect(readDestination(next)).toBe(expected);
});
