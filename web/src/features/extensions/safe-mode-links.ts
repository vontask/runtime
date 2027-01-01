import {
    lastWorkspace,
    leaveSafeMode,
    leaveSafeModeUrl,
    modeStorage,
    safeModeUrl,
    workspaceFromPath,
} from "./safe-mode";

/** Where the safe mode bar should send someone for the extension screens. */
export function safeModeTarget(): string | undefined {
    return workspaceFromPath(window.location.pathname) ?? lastWorkspace();
}

export function exitSafeMode(): void {
    leaveSafeMode(modeStorage());
}

export {leaveSafeModeUrl, safeModeUrl};
