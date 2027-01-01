import type {ReactElement} from "react";

import {Choice, type ChoiceOption} from "@/ui/field";

import type {PanelMode} from "./workload-drafts";
import {findOrigin, type Contribution, type Origin} from "./workload-layers";

interface PanelProps {
    readonly draft: PanelMode;
    readonly inherited: readonly Contribution[];
    readonly onChange: (draft: PanelMode) => void;
}

export function PanelSection({draft, inherited, onChange}: PanelProps): ReactElement {
    const origin: Origin | undefined = findOrigin(inherited, ["panelVariables"]);
    const supplied: boolean = draft === "supplied" || (draft === "inherit" && origin?.value === true);

    const options: readonly ChoiceOption<PanelMode>[] = [
        {value: "inherit", label: origin === undefined ? "Default" : "Inherit"},
        {value: "supplied", label: "Supply"},
        {value: "absent", label: "Do not supply"},
    ];

    return (
        <div className="grid grid-cols-[minmax(0,1fr)] gap-4">
            <Choice label="Variables of the panels" value={draft} options={options} onChange={onChange} />
            <p className="break-words text-ink-mute">
                {draft === "inherit" && origin !== undefined && `Set by ${origin.label}. `}
                {supplied
                    ? "The application receives SERVER_IP, SERVER_PORT, SERVER_MEMORY, P_SERVER_UUID, TZ, and the "
                        + "others that the panels set. A variable in the environment of the workload takes precedence."
                    : "The application receives only the environment that the workload sets."}
            </p>
        </div>
    );
}
