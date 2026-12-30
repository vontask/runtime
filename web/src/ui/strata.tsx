import type {ReactElement} from "react";

export type StratumState = "absent" | "adds" | "wins";

export interface Stratum {
    readonly key: string;
    readonly label: string;
    /** Environment layers sit inset on the scope they belong to. */
    readonly environment: boolean;
    readonly state: StratumState;
    /** The layer belongs to the scope being viewed. */
    readonly here: boolean;
}

function colourLayer({state, here}: Stratum): string {
    if (state === "absent") {
        return "bg-edge/45";
    }

    if (here) {
        return "bg-here";
    }

    return state === "wins" ? "bg-ink" : "bg-ink-mute";
}

function describeLayers(layers: readonly Stratum[]): string {
    const active: readonly Stratum[] = layers.filter(layer => layer.state !== "absent");

    if (active.length === 0) {
        return "No layer sets this.";
    }

    return `Set by ${active.map(layer => layer.label).join(", then ")}.`;
}

interface Row {
    readonly general: Stratum;
    readonly specific: Stratum | undefined;
}

function pairLayers(layers: readonly Stratum[]): readonly Row[] {
    return layers.flatMap((layer, index) => {
        const next: Stratum | undefined = layers[index + 1];

        return layer.environment ? [] : [{general: layer, specific: next?.environment === true ? next : undefined}];
    });
}

/**
 * A core sample of the layers a value passed through. The workspace root is the bottom row and the viewed scope the top
 * one, so an override is recognisable by where the colour sits. The short bar is the scope's environment layer.
 */
export function Strata({layers}: {readonly layers: readonly Stratum[]}): ReactElement {
    const stacked: boolean = layers.filter(layer => !layer.environment).length === 1;

    // A single scope shows its environments as rows of their own.
    const rows: readonly Row[] = stacked
        ? layers.map(layer => ({general: layer, specific: undefined}))
        : pairLayers(layers);

    return (
        <span
            role="img"
            aria-label={describeLayers(layers)}
            title={describeLayers(layers)}
            className="inline-flex w-6 shrink-0 flex-col-reverse gap-0.5"
        >
            {rows.map(({general, specific}) => (
                <span key={general.key} className="flex h-[3px] gap-0.5">
                    <span className={`flex-1 ${general.environment ? "ml-2" : ""} ${colourLayer(general)}`} />
                    {specific !== undefined && <span className={`w-2 ${colourLayer(specific)}`} />}
                </span>
            ))}
        </span>
    );
}
