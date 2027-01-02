import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {Icon} from "@/ui/icon";
import {Popover} from "@/ui/popover";

import {ScopeTree} from "./scope-tree";
import {useWorkspace} from "./workspace";

/** Stands in for the tree of applications on a page that has a tree of its own. */
export function ScopeSwitch({node}: {readonly node: ScopeNode}): ReactElement {
    const {name} = useWorkspace();
    const [open, setTreeOpen] = useState(false);
    const {scope} = node;

    return (
        <Popover
            label="Applications and groups"
            open={open}
            onChange={setTreeOpen}
            trigger={(
                <button
                    type="button"
                    title="Open another application or group"
                    className="flex h-7 max-w-60 min-w-0 items-center gap-1.5 rounded-sm px-2 inset-ring inset-ring-line hover:bg-hover aria-expanded:bg-hover pointer-coarse:h-10"
                >
                    <Icon name={scope.kind} size={14} className="shrink-0 text-ink-mute" />
                    <span className="truncate">{scope.kind === "root" ? name : scope.name}</span>
                    <span className="sr-only">, open another application or group</span>
                    <Icon name="down" size={12} className="shrink-0 text-ink-mute" />
                </button>
            )}
        >
            <div className="-m-3 flex h-[min(28rem,70vh)] w-[min(20rem,calc(100vw-1rem))] flex-col">
                <ScopeTree onOpen={() => setTreeOpen(false)} />
            </div>
        </Popover>
    );
}
