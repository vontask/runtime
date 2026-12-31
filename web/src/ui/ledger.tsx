import type {ReactElement, ReactNode} from "react";

import {Button} from "./button";

interface LedgerProps {
    readonly label: string;
    readonly columns: readonly string[];
    readonly children: ReactNode;
}

/** A ruled table. On a phone each row becomes a block and every cell carries its column name. */
export function Ledger({label, columns, children}: LedgerProps): ReactElement {
    return (
        <table aria-label={label} className="ledger">
            <thead>
                <tr>
                    {columns.map((column, index) => (
                        <th key={column === "" ? index : column} scope="col">
                            {column === "" ? <span className="sr-only">Actions</span> : column}
                        </th>
                    ))}
                </tr>
            </thead>
            <tbody>{children}</tbody>
        </table>
    );
}

interface CellProps {
    /** The column name shown on a phone. Omit it for the leading cell and for actions. */
    readonly label?: string;
    readonly children?: ReactNode;
}

export function Cell({label, children}: CellProps): ReactElement {
    // On a phone the label is a grid column, so the content has to stay together as the other one.
    return <td data-label={label}>{label === undefined ? children : <div>{children}</div>}</td>;
}

interface MoreProps {
    readonly query: {
        readonly hasNextPage: boolean;
        readonly isFetchingNextPage: boolean;
        readonly fetchNextPage: () => unknown;
    };
    readonly label?: string;
}

export function More({query, label = "Load older"}: MoreProps): ReactElement | null {
    if (!query.hasNextPage) {
        return null;
    }

    return (
        <Button className="mt-4" busy={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
            {label}
        </Button>
    );
}
