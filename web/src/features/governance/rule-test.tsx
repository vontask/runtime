import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Field, Input} from "@/ui/field";

import {readEffect, writeDiscovery, type DiscoveryDraft, type DiscoveryEffect, type InheritedRule} from "./loop-settings";
import {findDecisive} from "./path-pattern";
import {PolicyPlace} from "./policy-place";

const OUTCOMES: Readonly<Record<DiscoveryEffect, string>> = {
    list: "The file is listed without its text.",
    content: "The file is listed, and its text is collected if it is eligible.",
    adopt: "The file is imported without a person.",
    exclude: "The file is left out.",
};

interface TestProps {
    readonly rules: readonly DiscoveryDraft[];
    readonly before: readonly InheritedRule[];
    readonly after: readonly InheritedRule[];
    readonly onDecide: (ruleId: string | undefined) => void;
}

/** A rule of this policy has a position and an ID, and any other names its policy. */
interface Candidate extends Schema<"LoopDiscoveryRule"> {
    readonly id?: string | undefined;
    readonly position?: number;
    readonly policy?: InheritedRule["policy"];
}

function cleanPath(text: string): string {
    return text.trim().replace(/^\/+/u, "");
}

/** Says which rule decides a path, counting the rules of the policies above. */
export function RuleTest({rules, before, after, onDecide}: TestProps): ReactElement {
    const [path, setTestedPath] = useState("");

    const own: readonly Candidate[] = writeDiscovery(rules).map((rule, index) => ({
        ...rule,
        id: rules[index]?.id,
        position: index + 1,
    }));

    const ordered: readonly Candidate[] = [...before, ...own, ...after];
    const tested: string = cleanPath(path);
    const decisive: Candidate | undefined = tested === "" ? undefined : findDecisive(ordered, tested);

    function test(value: string): void {
        const name: string = cleanPath(value);

        setTestedPath(value);
        onDecide(name === "" ? undefined : findDecisive(ordered, name)?.id);
    }

    return (
        <div className="grid gap-1.5 rounded-sm bg-sunk px-3 py-3">
            <Field label="Test a path">
                {links => (
                    <Input
                        {...links}
                        code
                        placeholder="plugins/Shop/config.yml"
                        value={path}
                        onChange={event => test(event.target.value)}
                    />
                )}
            </Field>
            <p role="status" className="min-h-5 text-ink-soft">
                {tested !== "" && decisive === undefined && "No rule matches, so the file is not listed."}
                {decisive?.position !== undefined && `Rule ${decisive.position} decides. `}
                {decisive?.policy !== undefined && (
                    <>
                        The rule <code className="font-mono text-code text-ink">{decisive.pattern}</code> of{" "}
                        <PolicyPlace policy={decisive.policy} /> decides.{" "}
                    </>
                )}
                {decisive !== undefined && OUTCOMES[readEffect(decisive)]}
            </p>
        </div>
    );
}
