import {useMutation, useQueryClient} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {securityQuery} from "@/api/queries";
import {Dialog, Form} from "@/ui/dialog";

import {CodeList} from "./code-list";

export function CodeDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/me/recovery-codes")),
        gcTime: 0,
        onSuccess: () => client.invalidateQueries({queryKey: securityQuery.queryKey}),
    });

    if (mutation.data !== undefined) {
        return (
            <Dialog open title="New recovery codes" onClose={onClose}>
                <CodeList codes={mutation.data.codes} onDone={onClose} />
            </Dialog>
        );
    }

    return (
        <Dialog open title="Replace your recovery codes?" onClose={onClose}>
            <Form
                action="Replace codes"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>The codes you have now stop working immediately.</p>
            </Form>
        </Dialog>
    );
}
