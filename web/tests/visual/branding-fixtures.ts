import type {Schema} from "../../src/api/client";

import {uuid} from "./fixtures";

function wordmark(label: string, accent: string, ink: string): string {
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 160 48">'
        + `<rect width="40" height="40" y="4" rx="8" fill="${accent}"/>`
        + '<path d="M12 24h16M12 18h20M12 30h12" stroke="#ffffff" stroke-width="3"/>'
        + `<text x="50" y="31" font-family="sans-serif" font-size="20" font-weight="600" fill="${ink}">${label}</text>`
        + "</svg>";

    return "data:image/svg+xml," + encodeURIComponent(svg);
}

function symbol(accent: string): string {
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48">'
        + `<rect width="48" height="48" rx="10" fill="${accent}"/>`
        + '<path d="M11 24h26M11 17h26M11 31h17" stroke="#ffffff" stroke-width="4"/>'
        + "</svg>";

    return "data:image/svg+xml," + encodeURIComponent(svg);
}

function image(digest: string, url: string, width: number, height: number): Schema<"BrandingImage"> {
    return {digest, contentType: "image/svg+xml", width, height, url};
}

const lightLogo = wordmark("Northwind", "#0055cc", "#16181c");
const darkLogo = wordmark("Northwind", "#66aaff", "#f3f4f6");
const mark = symbol("#0055cc");

/** A configured installation used only to look at the branding screen. */
export const CUSTOM_BRANDING: Schema<"Branding"> = {
    revision: 4,
    applicationName: "Northwind Cloud",
    shortName: "Northwind",
    accentLight: "#0055cc",
    accentDark: "#66aaff",
    supportUrl: "https://support.northwind.example",
    supportLabel: "Contact Northwind support",
    signInMessage: "Use your Northwind work account.\nAsk an operator if you need access.",
    logoLight: image(uuid("logo-light").replaceAll("-", "").padEnd(64, "a"), lightLogo, 160, 48),
    logoDark: image(uuid("logo-dark").replaceAll("-", "").padEnd(64, "b"), darkLogo, 160, 48),
    mark: image(uuid("mark").replaceAll("-", "").padEnd(64, "c"), mark, 48, 48),
    favicon: image(uuid("favicon").replaceAll("-", "").padEnd(64, "d"), mark, 48, 48),
};
