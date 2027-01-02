# Runtime Dashboard

This is the web interface of Vontask Runtime. It uses only the public API in `api/openapi.yaml`. Read
[`+docs/interface-design.md`](../+docs/interface-design.md) before changing anything a person sees, and
[`+docs/accessibility.md`](+docs/accessibility.md) for how keyboard use, focus, announcements, and contrast are checked.

## Commands

Run these from `web/`.

| Command | Effect |
| --- | --- |
| `pnpm dev` | Serves the dashboard and proxies `/api` to `RUNTIME_SERVER_URL`, by default `http://127.0.0.1:8080` |
| `pnpm build` | Type-checks and writes `dist/` |
| `pnpm test` | Runs unit and component tests |
| `pnpm test:visual` | Builds `dist/`, then checks every screen in both themes and two sizes, and writes screenshots to `../.data/screenshots` |
| `pnpm lint` | Runs ESLint |
| `pnpm typecheck` | Runs the TypeScript compiler |
| `pnpm generate` | Regenerates `src/api/generated` from the API contract |

The visual tests need Chromium. Install it once with `pnpm exec playwright install chromium`.

## Layout

| Path | Contents |
| --- | --- |
| `src/api` | Typed client, queries, event feed, scope tree, and permission checks |
| `src/app` | Router, shell, navigation, and workspace context |
| `src/features` | Screens, grouped by the part of the product they belong to |
| `src/ui` | Design system components, which know nothing about the product's data |
| `src/styles` | Design tokens and base styles |
| `tests/unit` | Vitest tests |
| `tests/visual` | Playwright checks with the API replaced by fixtures. Application code never contains sample data |

## Data

Every query key is `[workspaceId, resource, ...]`. The event stream names the resource that changed, and the feed
refreshes that resource and those that depend on it. When the server cannot resume the stream, or sends an event the
dashboard does not know, everything is refreshed. While the stream is down the shell says so.

The dashboard hides controls a person has no permission to use, but that is only a courtesy; the server decides every
request. A revealed secret stays in component state for 30 seconds and never enters the query cache.
