// @vitest-environment node
import {describe, expect, it} from "vitest";

import {describeUsage} from "@/features/settings/key-panel";
import {readRole} from "@/features/settings/role-field";
import {describeSignIn} from "@/features/settings/user-panel";

const ACCOUNT = {
    user: {id: "u1", email: "ada@example.com", name: "Ada", administrator: false},
    password: false,
    secondFactor: false,
    providers: [],
    createdAt: "2026-11-30T04:20:00Z",
};

describe("how an account signs in", () => {
    it("names the password, providers, and second factor", () => {
        const linked = {...ACCOUNT, password: true, providers: ["Directory"], secondFactor: true};

        expect(describeSignIn(linked)).toBe("Password, Directory, with a second factor");
    });

    it("says when there is no way in", () => {
        expect(describeSignIn(ACCOUNT)).toBe("No way to sign in");
    });
});

describe("what still needs a master key", () => {
    it("counts only what remains, and is empty when nothing does", () => {
        const usage = {secretVersions: 1_200, credentials: 1, signInSecrets: 0, auditChains: 0};

        expect(describeUsage(usage)).toBe("1,200 secret versions, 1 destination credential");
        expect(describeUsage({secretVersions: 0, credentials: 0, signInSecrets: 0, auditChains: 0})).toBe("");
    });
});

describe("a chosen role", () => {
    it("is a built-in by name and a custom one by ID", () => {
        expect(readRole("operator")).toEqual({role: "operator"});
        expect(readRole("0198-release")).toEqual({role: "custom", roleId: "0198-release"});
    });
});
