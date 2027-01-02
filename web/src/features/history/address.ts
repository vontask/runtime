import {useNavigate, useSearch} from "@tanstack/react-router";
import {useCallback} from "react";

import {KEYS, readCriteria, type Criteria} from "./criteria";

type Update = (change: Partial<Criteria>) => void;

/** Keeps the filters in the address, so that a link or a reload shows the same records. */
export function useCriteria(): readonly [Criteria, Update] {
    const criteria: Criteria = useSearch({strict: false, select: readCriteria});
    const navigate = useNavigate();

    const update: Update = useCallback(change => {
        const renamed = Object.entries(change).map(([name, value]) => [KEYS[name as keyof Criteria], value] as const);

        void navigate({
            to: ".",
            search: previous => Object.fromEntries(
                Object.entries({...previous, ...Object.fromEntries(renamed)})
                    .filter(([, value]) => value !== undefined && value !== ""),
            ),
            replace: true,
        });
    }, [navigate]);

    return [criteria, update];
}
