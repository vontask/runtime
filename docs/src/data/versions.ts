export interface DocumentationVersion {
    id: string;
    label: string;
    current?: boolean;
}

/**
 * The versions of the documentation that exist. Until the first release there is only the development version, and
 * the switcher stays hidden. A new release adds an entry here and its own build, as public-documentation.md requires.
 */
export const versions: DocumentationVersion[] = [
    { id: "development", label: "Development", current: true },
];
