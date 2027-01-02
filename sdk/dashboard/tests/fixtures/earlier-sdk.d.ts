/** What the tests use of `earlier-sdk.js`, a build of the SDK from before the dashboard had any later theme token. */
export interface EarlierTheme {
    readonly mode: string;
    readonly tokens: Readonly<Record<string, string>>;
    readonly revision: number;
}

export interface EarlierClient {
    readonly theme: EarlierTheme;
    onTheme(listener: (theme: EarlierTheme) => void): () => void;
    close(): void;
}

export function connect(options?: {readonly timeoutMs?: number; readonly autoResize?: boolean}): Promise<EarlierClient>;
export function parseHostMessage(data: unknown): {readonly type: string} | undefined;
