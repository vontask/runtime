# Code Style

Apply [general code style](../code-style.md) and the [general](../design-patterns.md) and [TypeScript](design-patterns.md) design rules when designing, writing, refactoring or reviewing TypeScript. Only explicit TypeScript differences below override general rules. Enforce binding lengths and function sectors first, exact type and module families and placement next, then layout. Apply every rule as you write new, generated or intentionally changed code. Leave unrelated legacy code alone. Idiom, convenience, readability and tool defaults never excuse violations.

# Annotated Contents

- [Function Sectors](#function-sectors) - **Mandatory:** Count callable declarations, components and hook prefixes consistently.
- [Binding Names](#binding-names) - **Mandatory:** Count destructured targets, props, parameters and state pairs.
- [Types And Inference](#types-and-inference) - **Mandatory:** Expose contracts and preserve contextual typing without unchecked assertions.
- [Modules And Declarations](#modules-and-declarations) - **Mandatory:** Preserve runtime imports, type relationships and class semantics.
- [Expressions And Spacing](#expressions-and-spacing) - **Mandatory:** Resolve statement categories before applying wrapping and guard rules.
- [JSX And Events](#jsx-and-events) - **Mandatory:** Preserve hook order, JSX text and event contracts.
- [Review Checklist](#review-checklist) - **Mandatory:** Separate compiler and formatter coverage from semantic enforcement.

# Function Sectors

Apply [sector precedence](../code-style.md#function-and-method-sectors) in the owning module, class, interface, object or local scope. Follow the actual operation family first, otherwise the preceding applicable declaration, then the following one, then surrounding owners. An export, overload list or file boundary cannot create a convenient new family.

| Declaration | Treatment |
|---|---|
| Named function, method, named expression, callback or arrow defining an operation | Count the operation name. A variable or field holding it must also satisfy binding rules. A function declaration itself has no three-word ceiling. |
| Overloads, explicit overrides and interface implementations | Keep the contracted spelling. Count an overload set once and explicit implementations as context even when imposed neighbours differ. |
| Getter and setter syntax | Count the shared property name once for the pair. Preserve the property API. A backing field is a separate binding. |
| Component | Use PascalCase and satisfy both the operation sector and the exact sibling component family. Count a variable-defined component as a binding too. |
| Custom hook | Use `use` followed by a capitalised meaningful concept. Count `use`. The prefix constrains only the prefix. |
| Constructor, anonymous callback, call signature without a name, generated member absent from source or strictly prescribed lifecycle hook | Skip in both directions. Named parameters still count. |

`useProfile` and `useSession` form an even hook family. `useCurrentProfile` would break it. `handleProfileChange` and `handleSessionChange` form a separate odd event family. An imposed JSX property such as `onClick` does not name the function passed to it. Preserve framework route exports and file conventions only where required. An explicit contract method supplies context unless it is a prescribed lifecycle hook. Never add wrappers or aliases to evade parity.

# Binding Names

Use lower camel case for values, parameters, fields and functions, PascalCase for named types and components, upper snake case for fixed module constants. Ordinary local `const` bindings retain lower camel case. Count each acronym and numeric component under [identifier vocabulary](../code-style.md#identifier-vocabulary). A private `#`, optional marker or rest token adds nothing. Preserve external keys, framework attributes and protocol casing exactly. Use Australian English for authored names.

Apply [binding parity](../code-style.md#binding-parity) and the three-word maximum to locals, constants, data properties, prop fields, enum values, catch and iteration names, callback inputs and variable aliases. Imported contracts retain their declaration kind. Type-only names follow type families. A freely chosen value import alias is a binding. A literal wire key or string discriminant value creates no variable.

* Expand a pattern mentally in source order. Count bound names at every depth including defaults and rest. Ignore holes, source keys and computed expressions as declarations. In `{ user_id: userId, full_name: fullName }` both bindings are even. Shorthand must satisfy the property and binding contracts. Keep a required key and choose a compliant target when they differ.
* All names introduced by one parameter list share parity, including nested patterns. The erased `this` parameter is prescribed. Parameter properties participate in both the parameter and field sequences. Satisfy both. Use ordinary construction with explicit fields if the roles genuinely require different names.
* A result tuple is one group. `[open, setOpen]` mixes one and two. For a visibility flag use `[visible, setPanelVisible]` when the action controls the panel. Both are odd. `[panelVisible, setPanelVisible]` fails. The setter is also a named operation when it defines an operation in the local family. Never drop a required word, pad a setter or split a tuple to hide the mismatch.
* Related `startDate` and `endDate` establish even parity. A lone following `zone` inherits even parity even across a mandatory gap. `timeZone` fits. `selectedUserTimeZone` exceeds the limit. A new group requires at least two independently related declarations.

Here the state pair counts one and three. The operation `toggle` takes the previous value from React. The result fields each count one. The hook itself has two words and supplies even context to its sibling hooks.

```ts
import {useState} from "react";

interface PanelState {
    readonly visible: boolean;
    readonly toggle: () => void;
}

export function usePanel(): PanelState {
    const [visible, setPanelVisible] = useState(false);

    function toggle(): void {
        setPanelVisible(previous => !previous);
    }

    return {visible, toggle};
}
```

# Types And Inference

Give explicit types to exported values, parameters, class fields, return values including `void`, public callbacks and asynchronous results (`Promise<Result>`). Annotate named local functions too. Omit types on contextually typed inline callbacks when the parameter and result contract is supplied by the caller. Keep inference for destructured parts of a typed source, obvious primitive literals, direct construction and generic calls whose precise result would otherwise be widened or restated at disproportionate length. Otherwise give locals explicit types. Type empty collections, nullable initial state and ambiguous accumulators at the point of creation.

Use `const` unless rebinding is required, then `let` in the smallest scope. Never use `var`. Use `readonly` on stable properties, arrays and tuples at read-only boundaries. Neither `readonly` nor `as const` freezes nested runtime objects. Use `satisfies` where supported to check a shape while retaining useful inferred detail. Never substitute an assertion for validation.

Keep strict null distinctions. Treat external data and caught values as `unknown` until narrowed. Avoid `any` except at an unavoidable untyped boundary with immediate containment. Guard missing indexed entries even when compiler settings assume presence. Use `??` for nullish defaults, preserve valid zero, false and empty strings and distinguish an omitted key from an explicitly undefined value. Reject non-null assertions without a proven invariant that cannot be expressed by narrowing.

# Modules And Declarations

Keep required directives first. Group external, internal and relative imports with one gap between groups and sort within each where evaluation order permits. Use `import type` and `export type` for type-only edges. Preserve runtime dependencies used in decorators, computed values and JSX. Keep required side-effect imports in execution order. Prefer explicit named exports. Keep prescribed default exports. Do not expose private dependencies through wildcard re-exports.

Separate declarations and distinct class members by one blank line. Group related single-line fields by purpose, visibility, static ownership and mutability. Isolate decorated or multiline fields. Keep decorators attached in order. Keep overloads adjacent to their implementation. Use `override` on actual overrides where supported. Retain `this.` for instance resolution. Never detach a method that relies on its receiver.

Use interfaces for object contracts and aliases for unions, tuples and transformations as specified by [type design](design-patterns.md#contracts-and-variants). Keep generic parameters meaningful, using `T` for a single obvious type. Count type parameters separately from value inputs. Use `<T,>` to disambiguate a single unconstrained generic arrow in TSX. Never introduce a fake constraint for parsing.

# Expressions And Spacing

Follow the [general matrix](../code-style.md#statement-spacing). A destructuring declaration is one immutable or mutable declaration. A later destructuring write is one assignment led by its first actual target. Parenthesise object-pattern reassignment where required. Distinguish explicit `this`, locals, parameters, module values, types and unqualified calls. For standalone `await` or `void` use the underlying operation. A callback body has its own statement list. A multiline call containing it remains a multiline statement.

Use semicolons for terminated statements and type members. Keep one statement per line. Preserve directive prologues. Keep `return` and `throw` with the value or opening delimiter. Follow [operator placement](../code-style.md#expressions-and-calls), including trailing binary operators in wrapped `if`, `else if` and traditional `for` conditions. Lead continued union and intersection members with `|` and `&`. Parenthesise mixed nullish and logical operators. Preserve optional-chain boundaries.

Keep fitting lists compact. Expand parameters, arguments, imports and object literals one entry per continuation line with an aligned closer and trailing comma where legal. Omit terminal commas after rest parameters. Preserve meaningful data rows. Use shorthand only for the same semantic name. Preserve object spread order, getter effects and computed keys. A later spread can replace an earlier value.

Use function declarations for named reusable operations and arrows for lexical capture and callbacks. Keep a simple expression arrow compact. Parenthesise an object expression result. Use a braced body for guards or procedural work. Guard failure first, preserve narrowing and keep switch labels adjacent where they share a branch. Isolate transfers inside each branch. Treat a complete `try` chain as one compound statement.

```ts
export function readLabel(input: unknown): string | undefined {
    if (typeof input !== "string") {
        return undefined;
    }

    const label: string = input.trim();

    return label.length === 0 ? undefined : label;
}
```

Extract equivalent repeated reads, including getters and optional property paths, only within a stable observation. Do not move a read across a proxy trap, mutation, render, callback or suspension that can change it. Destructuring can invoke getters early or lose method binding.

# JSX And Events

Keep simple elements inline. For expanded opening tags place one prop per continuation line and align the closing delimiter with the tag. Indent children one level. Use braces for expressions, self-close empty elements and preserve visible whitespace. Avoid nested render ternaries. Keep ordinary hooks above conditional returns. Use a named handler for multi-step work, pass callbacks without invoking them during render and type events for the element handling them.

```tsx
import type {ReactElement} from "react";

interface ToggleProps {
    readonly active: boolean;
    readonly toggle: () => void;
}

export function ToggleButton({active, toggle}: ToggleProps): ReactElement {
    return <button type="button" aria-pressed={active} onClick={toggle}>Details</button>;
}
```

The two prop fields and both parameter targets are odd. The component and its props contract each belong to their own two-word family. The DOM spelling `aria-pressed` is imposed.

# Review Checklist

- Check authored words, contracted spellings, sectors, state tuples, destructured aliases, shorthand and prop domains. The general test exemption covers test code only.
- Use project compiler and ESLint checks for types, unsafe promises, hook ordering and dependencies. Review inferred public shapes, stale captures, meaningful gaps and repeated reads manually.
- Configure Prettier for compatible indentation, widths and delimiters. Print width is no hard limit. Exclude incompatible transformations narrowly and enforce required operator positions, grouping and JSX semantics directly. Never accept a conflicting rewrite or disable unrelated checks.
- Complete the [TypeScript design review](design-patterns.md#review-checklist).
