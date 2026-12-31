import js from "@eslint/js";
import stylistic from "@stylistic/eslint-plugin";
import hooks from "eslint-plugin-react-hooks";
import globals from "globals";
import tseslint from "typescript-eslint";

export default tseslint.config(
    {ignores: ["dist", "src/api/generated", "test-results", "playwright-report"]},
    js.configs.recommended,
    {
        files: ["**/*.{ts,tsx}"],
        extends: [tseslint.configs.recommendedTypeChecked],
        languageOptions: {
            globals: globals.browser,
            parserOptions: {projectService: true, tsconfigRootDir: import.meta.dirname},
        },
        plugins: {"react-hooks": hooks},
        rules: {
            ...hooks.configs.recommended.rules,
            "@typescript-eslint/consistent-type-imports": "error",
            "@typescript-eslint/explicit-module-boundary-types": "error",
            "@typescript-eslint/no-non-null-assertion": "error",
            // Leaving a property out through a rest pattern has to name it.
            "@typescript-eslint/no-unused-vars": ["error", {ignoreRestSiblings: true}],
            "@typescript-eslint/no-misused-promises": ["error", {checksVoidReturn: {attributes: false}}],
        },
    },
    {files: ["tests/**/*.{ts,tsx}"], rules: {"@typescript-eslint/no-non-null-assertion": "off"}},
    {files: ["public/*.js"], languageOptions: {globals: globals.browser}},
    {
        files: ["**/*.{js,ts,tsx}"],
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
            "style/max-len": ["error", {code: 120, ignoreUrls: true, ignorePattern: "( d=\"|^import |className=|^    [a-z]+: \"M)"}],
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
);
