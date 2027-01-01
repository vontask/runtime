import {QueryCache, QueryClient, QueryClientProvider} from "@tanstack/react-query";
import {RouterProvider} from "@tanstack/react-router";
import {StrictMode} from "react";
import {createRoot} from "react-dom/client";

import {ApiError} from "@/api/client";
import {router} from "@/app/router";
import {ThemeKeeper} from "@/app/theme";
import {BrandingProvider} from "@/features/branding/branding";
import {SafeModeHotkey} from "@/features/extensions/safe-mode-banner";
import {ThemeGate, ThemeProvider} from "@/features/extensions/theme/theme-provider";
import {ToastProvider} from "@/ui/toast";
import {TooltipProvider} from "@/ui/tooltip";

import "@/styles/index.css";

const RETRY_LIMIT = 2;

function endSession(error: Error): void {
    const {pathname, href} = router.state.location;

    if (!(error instanceof ApiError) || error.status !== 401 || pathname === "/sign-in" || pathname === "/setup") {
        return;
    }

    void router.navigate({to: "/sign-in", search: pathname === "/" ? {} : {next: href}});
}

const client = new QueryClient({
    queryCache: new QueryCache({onError: endSession}),
    defaultOptions: {
        queries: {
            staleTime: 5_000,
            // A 4xx answer is a decision, and asking again does not change it.
            retry: (count, error) => count < RETRY_LIMIT
                && !(error instanceof ApiError && error.status >= 400 && error.status < 500),
        },
    },
});

const container: HTMLElement | null = document.getElementById("root");

if (container === null) {
    throw new Error("index.html has no #root element");
}

createRoot(container).render(
    <StrictMode>
        <QueryClientProvider client={client}>
            <ThemeKeeper />
            <SafeModeHotkey />
            <ThemeProvider>
                <BrandingProvider>
                    <ThemeGate>
                        <TooltipProvider delayDuration={300}>
                            <ToastProvider>
                                <RouterProvider router={router} />
                            </ToastProvider>
                        </TooltipProvider>
                    </ThemeGate>
                </BrandingProvider>
            </ThemeProvider>
        </QueryClientProvider>
    </StrictMode>,
);
