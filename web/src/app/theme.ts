import {useEffect} from "react";

import {usePreference} from "./preference";

export type Theme = "system" | "light" | "dark";

export const THEMES = [
    {value: "system", label: "Match system"},
    {value: "light", label: "Light"},
    {value: "dark", label: "Dark"},
] as const satisfies readonly {readonly value: Theme; readonly label: string}[];

function readTheme(stored: string | undefined): Theme {
    return stored === "light" || stored === "dark" ? stored : "system";
}

/** The stored choice. `public/theme.js` applies the same rule before the first paint. */
export function useTheme(): [Theme, (theme: Theme) => void] {
    const [stored, storeTheme] = usePreference("theme");

    return [readTheme(stored), theme => storeTheme(theme === "system" ? undefined : theme)];
}

export function ThemeKeeper(): null {
    const [theme] = useTheme();

    useEffect(() => {
        const system: MediaQueryList = matchMedia("(prefers-color-scheme: dark)");

        function apply(): void {
            const automatic: string = system.matches ? "dark" : "light";

            document.documentElement.dataset["theme"] = theme === "system" ? automatic : theme;
        }

        apply();

        system.addEventListener("change", apply);

        return () => system.removeEventListener("change", apply);
    }, [theme]);

    return null;
}
