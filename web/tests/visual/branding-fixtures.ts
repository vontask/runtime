import type {Schema} from "../../src/api/client";

import {uuid} from "./fixtures";

function artwork(label: string, accent: string): string {
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 160 48">'
        + `<rect width="40" height="40" y="4" rx="8" fill="${accent}"/>`
        + '<path d="M12 24h16M12 18h20M12 30h12" stroke="#ffffff" stroke-width="3"/>'
        + `<text x="50" y="31" font-family="sans-serif" font-size="20" font-weight="600" fill="#16181c">${label}</text>`
        + "</svg>";

    return "data:image/svg+xml," + encodeURIComponent(svg);
}

function image(digest: string, url: string, width: number, height: number): Schema<"BrandingImage"> {
    return {digest, contentType: "image/svg+xml", width, height, url};
}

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
    logoLight: image(uuid("logo-light").replaceAll("-", "").padEnd(64, "a"), artwork("Northwind", "#0055cc"), 160, 48),
    logoDark: image(uuid("logo-dark").replaceAll("-", "").padEnd(64, "b"), artwork("Northwind", "#66aaff"), 160, 48),
    mark: image(uuid("mark").replaceAll("-", "").padEnd(64, "c"), artwork("N", "#0055cc"), 48, 48),
    favicon: image(uuid("favicon").replaceAll("-", "").padEnd(64, "d"), artwork("N", "#0055cc"), 48, 48),
};
