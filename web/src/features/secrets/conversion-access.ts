import type {Permission} from "@/api/access";
import type {Schema} from "@/api/client";

export type ConversionTarget = Schema<"ConversionTarget">;

/** A chosen conversion. It stays as chosen while its own success changes what the variables hold. */
export interface Conversion {
    readonly target: ConversionTarget;
    /** The published entries to convert. */
    readonly entries: readonly string[];
}

/** Needed at a variable's place to turn its plaintext into a secret. */
export const PROTECTION_PERMISSION: Permission = "secret.write";

/** Needed at a variable's place to publish the value of its secret as plaintext. */
export const EXPOSURE_PERMISSION: Permission = "secret.declassify";

/** The conversion that a published variable can take, by what it holds now. */
export function readTarget({variable}: Schema<"Entry">): ConversionTarget | undefined {
    if (variable === undefined) {
        return undefined;
    }

    return variable.secret === undefined ? "secret" : "plaintext";
}

export function choosePermission(target: ConversionTarget): Permission {
    return target === "secret" ? PROTECTION_PERMISSION : EXPOSURE_PERMISSION;
}
