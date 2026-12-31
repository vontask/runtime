/** What the server sends and expects: WebAuthn's JSON form, with binary values encoded as base64url. */
type PasskeyJson = Record<string, unknown>;

/** Browsers offer passkeys only on HTTPS or localhost. */
export function supportsPasskeys(): boolean {
    return typeof PublicKeyCredential !== "undefined" && "parseCreationOptionsFromJSON" in PublicKeyCredential;
}

async function askBrowser(request: () => Promise<Credential | null>): Promise<PasskeyJson> {
    let credential: Credential | null;

    try {
        credential = await request();
    } catch (exception) {
        if (exception instanceof DOMException && exception.name === "InvalidStateError") {
            throw new Error("This device already holds a passkey for your account.", {cause: exception});
        }

        // Browsers hide the reason on purpose, so that a page cannot learn which passkeys exist.
        throw new Error("The passkey request was cancelled or timed out. Try again.", {cause: exception});
    }

    if (!(credential instanceof PublicKeyCredential)) {
        throw new Error("The browser did not return a passkey.");
    }

    return credential.toJSON() as PasskeyJson;
}

export function createPasskey(options: PasskeyJson): Promise<PasskeyJson> {
    return askBrowser(() => navigator.credentials.create({
        publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(
            options as unknown as PublicKeyCredentialCreationOptionsJSON,
        ),
    }));
}

export function answerPasskey(options: PasskeyJson): Promise<PasskeyJson> {
    return askBrowser(() => navigator.credentials.get({
        publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(
            options as unknown as PublicKeyCredentialRequestOptionsJSON,
        ),
    }));
}
