import type {Page} from "@playwright/test";

import type {Overrides} from "./serve";

export const SIZES = {desktop: {width: 1440, height: 900}, phone: {width: 390, height: 844}} as const;

export interface Screen {
    readonly name: string;
    readonly path: string;
    readonly overrides?: Overrides;
    readonly working?: boolean;
    readonly act?: (page: Page, size: keyof typeof SIZES) => Promise<void>;
}
