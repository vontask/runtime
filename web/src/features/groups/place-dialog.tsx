import type {ReactElement} from "react";

import {Dialog} from "@/ui/dialog";
import {Icon, type IconName} from "@/ui/icon";

interface OptionProps {
    readonly icon: IconName;
    readonly title: string;
    readonly detail: string;
    readonly onSelect: () => void;
}

function PlaceOption({icon, title, detail, onSelect}: OptionProps): ReactElement {
    return (
        <button
            type="button"
            onClick={onSelect}
            className="flex w-full items-start gap-3 rounded-sm px-3 py-3 text-left inset-ring inset-ring-edge/70 hover:bg-hover"
        >
            <Icon name={icon} className="mt-[3px] text-ink-mute" />
            <span>
                <span className="block font-semibold">{title}</span>
                <span className="block text-ink-soft">{detail}</span>
            </span>
        </button>
    );
}

interface DialogProps {
    readonly name: string;
    readonly target: string;
    /** Undefined where the reader may not include it, or where it already belongs. */
    readonly onInclude: (() => void) | undefined;
    /** Undefined where the reader may not move it, or where it already lives. */
    readonly onMove: (() => void) | undefined;
    readonly onClose: () => void;
}

/** Dragging cannot tell which of two very different things somebody means, so it asks. */
export function PlaceDialog({name, target, onInclude, onMove, onClose}: DialogProps): ReactElement {
    return (
        <Dialog open title={`Put ${name} into ${target}?`} onClose={onClose}>
            <div className="grid gap-2.5 px-5 pt-1 pb-5">
                {onInclude !== undefined && (
                    <PlaceOption
                        icon="link"
                        title="Add to group"
                        detail={`${name} also appears in ${target}. It stays where it lives and keeps its settings.`}
                        onSelect={onInclude}
                    />
                )}
                {onMove !== undefined && (
                    <PlaceOption
                        icon="group"
                        title="Change home"
                        detail={`${name} moves to ${target} and uses the settings there instead of its present ones.`}
                        onSelect={onMove}
                    />
                )}
            </div>
        </Dialog>
    );
}
