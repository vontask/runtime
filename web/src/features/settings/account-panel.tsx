import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {SecurityPanel} from "@/features/identity/security-panel";

export function AccountPanel(): ReactElement {
    const {principal} = useWorkspace();

    return <SecurityPanel user={principal.user} />;
}
