import {useNavigate, useSearch} from "@tanstack/react-router";
import {useCallback} from "react";

/** The filters that lists of live changes and of discovered files keep in the address. */
export interface ListAddress {
    readonly state?: string | undefined;
    readonly scope?: string | undefined;
    readonly search?: string | undefined;
    readonly show?: string | undefined;
}

type Update = (address: ListAddress) => void;

/** Reads the filters, and changes some of them without leaving the page. */
export function useAddress(): readonly [ListAddress, Update] {
    const address: ListAddress = useSearch({
        strict: false,
        select: ({state, scope, search, show}) => ({state, scope, search, show}),
    });

    const navigate = useNavigate();

    const update: Update = useCallback(change => {
        void navigate({
            to: ".",
            search: previous => Object.fromEntries(
                Object.entries({...previous, ...change}).filter(([, value]) => value !== undefined && value !== ""),
            ),
            replace: true,
        });
    }, [navigate]);

    return [address, update];
}
