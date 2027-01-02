const REASONS: Readonly<Record<string, string>> = {
    digest_mismatch: "The stored file does not match its checksum",
    backup_missing: "The file is no longer in storage",
};

/** Says why something went wrong, in words where the code is a known one. */
export function explainCode(code: string): string {
    return REASONS[code] ?? code.charAt(0).toUpperCase() + code.slice(1).replaceAll("_", " ");
}
