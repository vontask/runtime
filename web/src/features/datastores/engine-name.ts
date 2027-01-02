const NAMES: Readonly<Record<string, string>> = {
    mariadb: "MariaDB",
    mongodb: "MongoDB",
    mysql: "MySQL",
    postgres: "PostgreSQL",
    redis: "Redis",
    valkey: "Valkey",
};

/** Writes an engine as its makers do. An engine that Runtime does not know stays as it was entered. */
export function nameEngine(engine: string): string {
    return NAMES[engine] ?? engine;
}
