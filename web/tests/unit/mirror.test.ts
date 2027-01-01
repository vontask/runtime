import {describe, expect, it} from "vitest";

import type {Schema} from "../../src/api/client";
import {mirrorQuery, mirrorRecoveryQuery} from "../../src/api/queries";
import {
    keepsCredential,
    needsKeys,
    parseAddress,
    recoveryActions,
    restartsHistory,
} from "../../src/features/mirror/mirror-state";

const ssh = {
    url: "git@github.com:studio/runtime-mirror.git",
    branch: "main",
    credential: {kind: "ssh_key"},
    hostKeys: [{algorithm: "ssh-ed25519", fingerprint: "SHA256:a", publicKey: "ssh-ed25519 AAAA"}],
} as unknown as Schema<"Mirror">;

const https = {
    ...ssh,
    url: "https://github.com/studio/runtime-mirror.git",
    credential: {kind: "token"},
    hostKeys: [],
} as unknown as Schema<"Mirror">;

describe("mirror addresses", () => {
    it("reads every accepted form", () => {
        expect(parseAddress(ssh.url)).toEqual({kind: "ssh", host: "github.com:22"});

        expect(parseAddress("ssh://git@git.example.com:2222/a.git"))
            .toEqual({kind: "ssh", host: "git.example.com:2222"});

        expect(parseAddress("ssh://git@[2001:db8::1]/a.git")).toEqual({kind: "ssh", host: "[2001:db8::1]:22"});
        expect(parseAddress(https.url)).toEqual({kind: "https", host: "github.com:443"});
        expect(parseAddress("http://example.com/a.git")).toBeUndefined();
        expect(parseAddress("ssh://")).toBeUndefined();
    });

    it("never carries a token to another address", () => {
        expect(keepsCredential(https, https.url)).toBe(true);
        expect(keepsCredential(https, "https://example.com/a.git")).toBe(false);
        expect(keepsCredential(ssh, "git@example.com:a.git")).toBe(true);
        expect(keepsCredential(ssh, "https://example.com/a.git")).toBe(false);
    });

    it("asks for host keys only for another SSH host", () => {
        expect(needsKeys(ssh, "git@github.com:studio/other.git")).toBe(false);
        expect(needsKeys(ssh, "git@example.com:a.git")).toBe(true);
        expect(needsKeys(undefined, ssh.url)).toBe(true);
        expect(needsKeys(https, https.url)).toBe(false);
    });

    it("restarts the history for another address or branch", () => {
        expect(restartsHistory(ssh, ssh.url, "main")).toBe(false);
        expect(restartsHistory(ssh, ssh.url, "mirror")).toBe(true);
    });
});

describe("recovery actions", () => {
    it("executes only a finished plan and resumes what stopped", () => {
        expect(recoveryActions({state: "succeeded", dryRun: true}))
            .toEqual({execute: true, resume: false, cancel: false});

        expect(recoveryActions({state: "waiting", dryRun: false}))
            .toEqual({execute: false, resume: true, cancel: true});

        expect(recoveryActions({state: "succeeded", dryRun: false}))
            .toEqual({execute: false, resume: false, cancel: false});
    });
});

describe("mirror refresh", () => {
    it("reads a mirror again while it is still trying, which no event announces", () => {
        const {refetchInterval} = mirrorQuery("workspace");

        const period = (state: Schema<"Mirror">["state"]) => typeof refetchInterval === "function"
            && refetchInterval({state: {data: {...https, state}}} as Parameters<typeof refetchInterval>[0]);

        expect([period("pending"), period("failing")]).toEqual([5_000, 5_000]);
        expect([period("current"), period("disabled"), period("diverged")]).toEqual([false, false, false]);
    });
});

describe("recovery refresh", () => {
    it("reads a recovery again while it works, because waiting is never announced", () => {
        const {refetchInterval} = mirrorRecoveryQuery("workspace", "recovery");

        const period = (state: Schema<"MirrorRecovery">["state"]) => typeof refetchInterval === "function"
            && refetchInterval({state: {data: {state}}} as Parameters<typeof refetchInterval>[0]);

        expect([period("queued"), period("running")]).toEqual([5_000, 5_000]);
        expect([period("waiting"), period("succeeded"), period("failed")]).toEqual([false, false, false]);
    });
});
