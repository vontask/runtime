import {useRef} from "react";
import type {MouseEvent, ReactElement, ReactNode} from "react";
import {flushSync} from "react-dom";

import {Button} from "@/ui/button";

interface Identified {
    readonly id: string;
}

interface ListProps<Rule extends Identified> {
    /** Names the list, and each rule by its position in it. */
    readonly label: string;
    readonly noun: string;
    readonly rules: readonly Rule[];
    readonly problems: Readonly<Record<string, string>>;
    /** Shows positions and lets people move rules, because a later rule overrides an earlier one. */
    readonly ordered?: boolean;
    /** Marks the rule that decides the path being tested. */
    readonly decisive?: string | undefined;
    readonly limit: number;
    readonly create: (id: string) => Rule;
    readonly onChange: (rules: readonly Rule[]) => void;
    readonly children: (rule: Rule, update: (change: Partial<Rule>) => void) => ReactNode;
}

/** Rules that people add, change, and put in order. */
export function RuleList<Rule extends Identified>(props: ListProps<Rule>): ReactElement {
    const {label, noun, rules, problems, ordered = false, decisive, limit, create, onChange, children} = props;
    const list = useRef<HTMLOListElement>(null);

    function move({currentTarget}: MouseEvent<HTMLButtonElement>, from: number, to: number): void {
        const rule: Rule | undefined = rules[from];

        if (rule === undefined) {
            return;
        }

        flushSync(() => onChange(rules.toSpliced(from, 1).toSpliced(to, 0, rule)));

        // At either end the button is disabled and would lose the focus, so the opposite one takes it.
        if (currentTarget.disabled) {
            currentTarget.parentElement?.querySelector<HTMLElement>("button:not(:disabled)")?.focus();
        }
    }

    function remove(index: number): void {
        onChange(rules.toSpliced(index, 1));

        // The button that had the focus is gone, so the list takes it.
        list.current?.focus();
    }

    return (
        <div>
            <ol
                ref={list}
                tabIndex={-1}
                aria-label={label}
                className={`outline-none ${rules.length > 0 ? "mb-3 border-t border-rule" : ""}`}
            >
                {rules.map((rule, index) => {
                    const name: string = `${noun} ${index + 1}`;
                    const problem: string | undefined = problems[rule.id];

                    return (
                        <li
                            key={rule.id}
                            aria-label={name}
                            className={`flex items-start gap-3 border-b border-rule py-3 ${rule.id === decisive ? "-mx-3 bg-here-wash px-3" : ""}`}
                        >
                            {ordered && (
                                <span aria-hidden className="w-5 shrink-0 pt-2 text-right text-ink-mute tabular-nums">
                                    {index + 1}
                                </span>
                            )}
                            <div className="grid min-w-0 flex-1 gap-2">
                                {children(rule, change => onChange(rules.with(index, {...rule, ...change})))}
                                {problem !== undefined && <p className="text-note text-fail">{problem}</p>}
                            </div>
                            <div className="flex shrink-0 flex-col sm:flex-row sm:pt-1">
                                {ordered && (
                                    <>
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="up"
                                            aria-label={`Move ${name.toLowerCase()} up`}
                                            disabled={index === 0}
                                            onClick={event => move(event, index, index - 1)}
                                        />
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="down"
                                            aria-label={`Move ${name.toLowerCase()} down`}
                                            disabled={index === rules.length - 1}
                                            onClick={event => move(event, index, index + 1)}
                                        />
                                    </>
                                )}
                                <Button
                                    small
                                    tone="quiet"
                                    icon="remove"
                                    aria-label={`Remove ${name.toLowerCase()}`}
                                    onClick={() => remove(index)}
                                />
                            </div>
                        </li>
                    );
                })}
            </ol>
            <Button
                small
                icon="add"
                disabled={rules.length >= limit}
                onClick={() => onChange([...rules, create(crypto.randomUUID())])}
            >
                Add {noun.toLowerCase()}
            </Button>
        </div>
    );
}

interface PartProps {
    readonly label: string;
    readonly wide?: boolean;
    readonly children: ReactNode;
}

/** Names one part of a rule above it, because a filled field no longer shows its placeholder. */
export function RulePart({label, wide = false, children}: PartProps): ReactElement {
    return (
        <label className={`grid content-start gap-1 ${wide ? "sm:col-span-2" : ""}`}>
            <span className="text-note text-ink-mute">{label}</span>
            {children}
        </label>
    );
}
