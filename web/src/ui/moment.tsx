import {useEffect, useState} from "react";
import type {ReactElement} from "react";

const MINUTE = 60;
const HOUR = 3600;
const DAY = 86400;

const EXACT = new Intl.DateTimeFormat("en-AU", {
    day: "numeric",
    month: "short",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
    second: "2-digit",
});

const SHORT = new Intl.DateTimeFormat("en-AU", {day: "numeric", month: "short", year: "numeric"});

export function formatExact(instant: string): string {
    return EXACT.format(new Date(instant));
}

export function formatRelative(instant: string, now: number): string {
    const seconds: number = Math.round((now - Date.parse(instant)) / 1000);

    // The clock that renders this is up to ten seconds old, so what has just happened can seem to lie ahead.
    if (seconds <= -10) {
        const ahead: number = -seconds;

        if (ahead < HOUR) {
            return `in ${Math.max(1, Math.round(ahead / MINUTE))} min`;
        }

        return ahead < DAY ? `in ${Math.round(ahead / HOUR)} h` : SHORT.format(new Date(instant));
    }

    if (seconds < 10) {
        return "now";
    }

    if (seconds < MINUTE) {
        return `${seconds} s ago`;
    }

    if (seconds < HOUR) {
        return `${Math.floor(seconds / MINUTE)} min ago`;
    }

    if (seconds < DAY) {
        return `${Math.floor(seconds / HOUR)} h ago`;
    }

    return seconds < DAY * 7 ? `${Math.floor(seconds / DAY)} d ago` : SHORT.format(new Date(instant));
}

export function formatSpan(start: string, end: string | undefined, now: number): string {
    const finish: number = end === undefined ? now : Date.parse(end);
    const seconds: number = Math.max(0, Math.round((finish - Date.parse(start)) / 1000));

    if (seconds < MINUTE) {
        return `${seconds} s`;
    }

    if (seconds < HOUR) {
        return `${Math.floor(seconds / MINUTE)} min ${seconds % MINUTE} s`;
    }

    return `${Math.floor(seconds / HOUR)} h ${Math.floor((seconds % HOUR) / MINUTE)} min`;
}

export function useClock(period = 10_000): number {
    const [now, setNow] = useState(() => Date.now());

    useEffect(() => {
        const timer = setInterval(() => setNow(Date.now()), period);

        return () => clearInterval(timer);
    }, [period]);

    return now;
}

export function Moment({at}: {readonly at: string}): ReactElement {
    const now: number = useClock();

    return <time dateTime={at} title={formatExact(at)} className="whitespace-nowrap">{formatRelative(at, now)}</time>;
}
