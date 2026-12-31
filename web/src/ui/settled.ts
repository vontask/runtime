import {useEffect, useState} from "react";

const DELAY = 400;

/** Follows a value once it has stopped changing, so typing does not send a request for every key. */
export function useSettled<T>(value: T): T {
    const [settled, setSettledValue] = useState(value);

    useEffect(() => {
        const timer = setTimeout(() => setSettledValue(value), DELAY);

        return () => clearTimeout(timer);
    }, [value]);

    return settled;
}
