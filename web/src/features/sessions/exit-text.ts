import type {Schema} from "@/api/client";

type Exit = Pick<Schema<"Crash">, "exitCode" | "memoryExhausted">;

/** Codes with an established meaning. Those above 128 stand for the signal that ended the process. */
const REASONS: ReadonlyMap<number, string> = new Map([
    [0, "Exited without an error"],
    [126, "The command could not be executed"],
    [127, "The command was not found"],
    [130, "Interrupted (SIGINT)"],
    [134, "Aborted itself (SIGABRT)"],
    [135, "Accessed memory incorrectly (SIGBUS)"],
    [136, "Failed on an arithmetic error (SIGFPE)"],
    [137, "Killed (SIGKILL), possibly for using too much memory"],
    [139, "Accessed memory it does not own (SIGSEGV)"],
    [143, "Asked to stop from outside Runtime (SIGTERM)"],
]);

export function describeExit({exitCode, memoryExhausted}: Exit): string {
    return memoryExhausted
        ? "Killed at its memory limit"
        : REASONS.get(exitCode) ?? "Exited with an error";
}
