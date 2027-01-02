import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {signOut} from "@/api/client";
import {safeModeUrl} from "@/features/extensions/safe-mode";
import {useThemePreview} from "@/features/extensions/theme/theme-provider";
import {Button} from "@/ui/button";
import {Divider, Heading, Item, Menu} from "@/ui/menu";
import {useToast} from "@/ui/toast";

import {THEMES, useTheme} from "./theme";
import {useWorkspace} from "./workspace";

export function AccountMenu(): ReactElement {
    const {slug, principal} = useWorkspace();
    const [theme, setThemeChoice] = useTheme();
    const {endPreview} = useThemePreview();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const departure = useMutation({
        mutationFn: signOut,
        onSuccess: async address => {
            endPreview();

            if (address !== undefined) {
                location.assign(address);

                return;
            }

            await navigate({to: "/sign-in"});

            client.clear();
        },
        onError: error => announce(`Could not sign out. ${error.message}`, true),
    });

    return (
        <Menu trigger={<Button small tone="quiet" icon="member" aria-label={`Account: ${principal.name}`} />}>
            <div className="px-2 pt-1.5 pb-2">
                <p className="font-semibold">{principal.name}</p>
                {principal.user !== undefined && <p className="truncate text-note text-ink-mute">{principal.user.email}</p>}
            </div>
            <Divider />
            <Heading>Theme</Heading>
            {THEMES.map(({value, label}) => (
                <Item key={value} checked={theme === value} onSelect={() => setThemeChoice(value)}>{label}</Item>
            ))}
            <Divider />
            {principal.kind === "user" && (
                <Item
                    icon="lock"
                    onSelect={() => void navigate({
                        to: "/$workspace/settings/$section",
                        params: {workspace: slug, section: "account"},
                    })}
                >
                    Account and password
                </Item>
            )}
            <Item icon="warning" onSelect={() => window.location.assign(safeModeUrl(window.location.href))}>
                Open safe mode
            </Item>
            <Item icon="leave" onSelect={() => departure.mutate()}>Sign out</Item>
        </Menu>
    );
}
