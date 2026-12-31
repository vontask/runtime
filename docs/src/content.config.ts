import { defineCollection, z } from "astro:content";
import { docsLoader } from "@astrojs/starlight/loaders";
import { docsSchema } from "@astrojs/starlight/schema";

/** How far a capability described by a page has come. See +docs/public-documentation.md. */
export const statuses = ["available", "experimental", "planned"] as const;

export type PageStatus = (typeof statuses)[number];

export const collections = {
    docs: defineCollection({
        loader: docsLoader(),
        schema: docsSchema({
            extend: z.object({
                description: z.string().min(1),
                status: z.enum(statuses),
            }),
        }),
    }),
};
