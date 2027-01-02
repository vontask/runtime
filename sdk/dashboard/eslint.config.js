import js from "@eslint/js";
import stylistic from "@stylistic/eslint-plugin";
import globals from "globals";
import tseslint from "typescript-eslint";

export default tseslint.config(
    {ignores: ["dist", "node_modules", "tests/fixtures"]},
    js.configs.recommended,
    {
        files: ["**/*.{js,ts}"],
        plugins: {style: stylistic},
        rules: {
            "style/indent": ["error", 4, {SwitchCase: 1}],
            "style/semi": ["error", "always"],
            "style/quotes": ["error", "double", {avoidEscape: true}],
            "style/object-curly-spacing": ["error", "never"],
            "style/comma-dangle": ["error", "always-multiline"],
            "style/brace-style": ["error", "1tbs"],
            "style/arrow-parens": ["error", "as-needed"],
            "style/no-trailing-spaces": "error",
            "style/eol-last": "error",
            "style/no-multiple-empty-lines": ["error", {max: 1, maxBOF: 0, maxEOF: 0}],
            "style/padded-blocks": ["error", "never"],
            "style/max-len": ["error", {code: 120, ignoreUrls: true, ignorePattern: "(^import |className=)"}],
            "style/padding-line-between-statements": [
                "error",
                {blankLine: "always", prev: "*", next: ["return", "throw", "break", "continue"]},
                {blankLine: "always", prev: "*", next: ["if", "for", "while", "switch", "try", "function"]},
                {blankLine: "always", prev: ["if", "for", "while", "switch", "try", "function"], next: "*"},
                {blankLine: "always", prev: ["const", "let"], next: "*"},
                {blankLine: "always", prev: "*", next: ["const", "let"]},
                {blankLine: "any", prev: "singleline-const", next: "singleline-const"},
                {blankLine: "any", prev: "singleline-let", next: "singleline-let"},
                {blankLine: "always", prev: ["multiline-const", "multiline-expression"], next: "*"},
                {blankLine: "always", prev: "*", next: ["multiline-const", "multiline-expression"]},
                {blankLine: "any", prev: ["case", "default"], next: ["case", "default"]},
            ],
            curly: ["error", "all"],
        },
    },
    {
        files: ["src/**/*.ts"],
        extends: [tseslint.configs.recommendedTypeChecked],
        languageOptions: {
            globals: globals.browser,
            parserOptions: {projectService: true, tsconfigRootDir: import.meta.dirname},
        },
        rules: {
            "@typescript-eslint/consistent-type-imports": "error",
            "@typescript-eslint/explicit-module-boundary-types": "error",
            "@typescript-eslint/no-non-null-assertion": "error",
            "@typescript-eslint/no-unused-vars": ["error", {ignoreRestSiblings: true}],
        },
    },
    {
        files: ["tests/**/*.ts"],
        extends: [tseslint.configs.recommendedTypeChecked],
        languageOptions: {
            globals: globals.node,
            parserOptions: {projectService: true, tsconfigRootDir: import.meta.dirname},
        },
        rules: {
            "@typescript-eslint/consistent-type-imports": "error",
            "@typescript-eslint/no-non-null-assertion": "off",
        },
    },
    {files: ["scripts/*.mjs", "eslint.config.js"], languageOptions: {globals: globals.node}},
);
