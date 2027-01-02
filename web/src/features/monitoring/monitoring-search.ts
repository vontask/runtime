interface Named {
    readonly id: string;
    readonly name: string;
}

export interface MonitoringSearch {
    /** The applications that the text may mean. More than one has to be narrowed down first. */
    readonly applications: readonly Named[];
    readonly provider: string | undefined;
    readonly label: string | undefined;
    /** The words that stay when somebody picks one of the applications. */
    readonly rest: string;
    /** Whether nothing or too much matches, so that an answer would not be about what was typed. */
    readonly unclear: boolean;
}

const PROVIDERS: ReadonlySet<string> = new Set(["docker", "files", "pterodactyl", "pelican"]);

/** Reads one line as a label with an equals sign, the name of a provider, and otherwise the name of an application. */
export function readSearch(text: string, applications: readonly Named[]): MonitoringSearch {
    const words: readonly string[] = text.split(/\s+/).filter(word => word !== "");
    const label: string | undefined = words.find(word => word.includes("="));
    const provider: string | undefined = words.map(word => word.toLowerCase()).find(word => PROVIDERS.has(word));

    const name: string = words.filter(word => !word.includes("=") && !PROVIDERS.has(word.toLowerCase()))
        .join(" ")
        .toLowerCase();

    const similar: readonly Named[] = name === ""
        ? []
        : applications.filter(application => application.name.toLowerCase().includes(name));

    const exact: readonly Named[] = similar.filter(application => application.name.toLowerCase() === name);
    const found: readonly Named[] = exact.length > 0 ? exact : similar;

    return {
        applications: found,
        provider,
        label,
        rest: [label, provider].flatMap(word => word === undefined ? [] : [` ${word}`]).join(""),
        unclear: name !== "" && found.length !== 1,
    };
}
