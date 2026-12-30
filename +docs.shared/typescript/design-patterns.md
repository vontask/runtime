# Design Patterns

Apply [general design patterns](../design-patterns.md), [general code style](../code-style.md) and [TypeScript code style](code-style.md) when designing, writing, refactoring or reviewing TypeScript. Only explicit TypeScript differences below override general rules. Enforce binding lengths and function sectors first, exact type and module families and placement next, then layout. Apply every rule as you write new, generated or intentionally changed code. Leave unrelated legacy code alone. Idiom, convenience, readability and tool defaults never excuse violations.

# Annotated Contents

- [Applications And Packages](#applications-and-packages) - **Mandatory:** Separate features, reusable capabilities and runtime entry points.
- [Contracts And Variants](#contracts-and-variants) - **Mandatory:** Model valid states, exhaust alternatives and validate runtime inputs.
- [Dependencies And Registration](#dependencies-and-registration) - **Mandatory:** Give each resource one lifetime and each family one registration path.
- [Async Work And Errors](#async-work-and-errors) - **Mandatory:** Bound concurrency and give every rejection and cancellation an owner.
- [React Composition And State](#react-composition-and-state) - **Mandatory:** Place each state transition at its narrowest reliable owner.
- [Hooks And Effects](#hooks-and-effects) - **Mandatory:** Separate events from synchronisation and make cleanup symmetric.
- [Review Checklist](#review-checklist) - **Mandatory:** Trace package edges, domain states and ownership across renders and awaits.

# Applications And Packages

Identify the deployment boundary and dependency direction before choosing a directory. An application owns runtime state. Organise it by domain, nesting distinct concerns under their owner. Keep business rules independent of transport, framework, rendering and persistence. A backend route authenticates, validates and maps transport data, calls the responsible operation and translates the outcome. Enforce authorisation and invariants at the trusted operation boundary even when a UI already hides the action.

A frontend feature owns its model, interactions and view. Keep route files as framework entry points. Place components, hooks and adapters under their feature until they have an independent contract. For example, `features/orders/history` can own its query and list while `features/orders/checkout` owns submission. The history view must not import checkout internals. Put shared order rules at their common domain owner. Move a reusable control to a UI capability only when it is independent of order behaviour.

A library exposes capabilities through deliberate entry points. A workspace package is a dependency and release boundary, never a substitute for an internal folder. Keep browser, server and environment-neutral exports distinct. Shared contracts must not transitively load server credentials, database clients or DOM globals. Preserve package export maps, declaration visibility, module format and runtime resolution. A compiler path alias alone establishes no runtime mapping. Avoid re-export cycles and internal imports through a package's own public barrel.

Apply [exact naming families](../design-patterns.md#type-and-module-naming) to peer packages, feature directories, file modules, components, classes, interfaces and aliases by role. Count kebab-case segments as words. Ignore imposed extensions, package scopes and framework markers only. `OrderList` and `OrderCard` require two words. `OrderSummaryCard` fails in that family. `OrderListProps` and `OrderCardProps` form a separate three-word props family. An anonymous inline shape supplies no named nested type. Apply the nested rule to real nested types and keep namespace peers in their actual family.

# Contracts And Variants

Use an interface for a structural object contract with named members and intentional extension. Use a type alias for a union, tuple, mapped or conditional type, or a closed composition. An alias cannot seal an object at runtime. Keep declaration merging intentional. Do not use empty interfaces or marker prefixes to force naming. Use a class when construction, identity, encapsulated mutation or a runtime instance check is part of the domain. Prefer plain data for values crossing process, worker or rendering boundaries.

Use a literal discriminant when different states permit different data. Keep each payload on its own variant. Narrow before access. Require an exhaustive decision where every alternative matters. Avoid parallel optional fields and flags that admit impossible combinations. The following two variants make absence explicit. Adding another variant breaks the final assignment until handled.

```ts
export type LookupResult =
    | {readonly kind: "found"; readonly label: string}
    | {readonly kind: "missing"};

export function describeResult(result: LookupResult): string {
    switch (result.kind) {
        case "found":
            return result.label;
        case "missing":
            return "Unavailable";
    }

    const unreachable: never = result;

    return unreachable;
}
```

Validate untrusted JSON, environment variables, route parameters and messages before admitting them to a typed domain. A generic argument, interface, assertion or erased brand provides no runtime validation. Preserve the distinction between absent, null and empty values through serialization. Keep type parameters that relate inputs to outputs or several operations. Constrain the smallest required capability. Never let callers select an arbitrary return type without a corresponding decoder or other evidence.

# Dependencies And Registration

Build dependencies at an executable, request or feature boundary. Inject them through arguments, factory parameters, constructors or a scoped provider. Choose a closure for cohesive captured behaviour and a class for an instance with genuine invariants. Apply [service granularity](../design-patterns.md#service-granularity), including the 100-line threshold, across closures, hooks and classes performing service work. Splitting a service into files does not change its responsibilities. Keep stateless operations as named module functions with their domain or reusable capability. Never add a static utility class, dependency bag or singleton accessor for grouping.

Share one long-lived resource only inside its actual owner's scope. Keep connection pools at application scope and transactions, user credentials and server-rendered state at request scope. A module cache cannot guarantee a unique instance across workers, bundles or reloads. Do not acquire resources or register implementations during import. Release partially acquired resources on setup failure. Stop accepting work, settle owned operations and release resources in dependency order on shutdown.

For a registered family each implementation supplies a stable key and behaviour. The composition root passes the selected implementations to one family-owned builder. Reject duplicate or invalid keys before publication. Expose lookup through a read-only boundary and retain mutation privately. A service never imports the concrete list. An erased interface cannot execute registration. Never simulate an inherited hook with decorators, reflective scanning, ambient globals or side-effect imports. For dynamic subscriptions return a disposer tied to the registration's lifetime.

# Async Work And Errors

Await required work or return its promise to a responsible caller. Use independent concurrent operations only within an explicit bound. `Promise.all` propagates rejection without cancelling siblings. Arrange cancellation, settlement and cleanup where sibling work must stop. Avoid async `forEach` callbacks. A `void` prefix alone never handles rejection. For a void event contract use a synchronous handler that starts an explicitly handled promise or delegates to an owner that tracks it.

Propagate an `AbortSignal` through cancellable work. Check cancellation before publishing results from non-cancellable dependencies. Define which result wins when requests overlap. Release listeners, timers, streams and handles on success, failure and cancellation. Await cleanup before returning from an owning scope. Never return an unsettled promise from inside a `try` if its `finally` would release a resource that promise still needs.

Use domain results for expected alternatives and errors for exceptional failure. Narrow caught values, preserve the original cause when translating and distinguish cancellation from operational failure. Map errors to safe transport or UI messages at the boundary. Do not leak internal errors or silently convert a failed load to empty success.

# React Composition And State

Keep rendering pure. A component receives read-only props, derives display values and emits intent through named callbacks. Compose children or explicit slots for replaceable presentation. Avoid boolean combinations selecting unrelated workflows. Keep validation, persistence and domain decisions in the responsible domain operation. A feature hook may adapt that operation to React state. A presentation component must not reach into infrastructure to complete it.

* Keep transient state local. Lift shared state to the nearest common owner. For a controlled value the parent supplies the value and handles changes. For an uncontrolled value treat the initial prop as an initialiser only. Never mirror a controlled prop into a second writable source.
* Derive values during render. Use functional updates for transitions based on previous state and a reducer for related transitions that must preserve one invariant. Replace changed state without mutating previous snapshots. Use refs for imperative handles or retained values whose changes need no render.
* Give list items stable domain keys. Preserve component identity across renders by declaring component types outside render. Change a key only for an intended reset. Never use an array position for reorderable items.
* Use context for a real subtree dependency with an explicit provider lifetime. Scope providers to consumers, separate independent update domains and reject missing required providers. Avoid default values that silently create a second service. A custom hook shares logic. Each call owns separate local state unless it reads a common owner.

# Hooks And Effects

Call ordinary hooks unconditionally at the top level of a component or custom hook in stable order. Split a conditional child when it needs a separate lifetime. Preserve any framework-specific exceptions only for the exact API and supported version. Never call a component as an ordinary helper to reuse its hooks.

Run user-triggered work in event handlers. Use effects to synchronise with an external system after commit. Declare every reactive dependency, avoid stale closures and move stable non-reactive work outside the component. Never silence dependency diagnostics to force a schedule. Memoisation cannot establish correctness or resource ownership.

The subscription returns its own cleanup. React can release the previous subscription before replacing it. The hook name has two words and the two inputs are odd.

```ts
import {useEffect} from "react";

type Subscribe = (notify: () => void) => () => void;

export function useSubscription(subscribe: Subscribe, notify: () => void): void {
    useEffect(() => subscribe(notify), [subscribe, notify]);
}
```

Keep effect setup synchronous. Start asynchronous work inside it with explicit error handling. Cleanup cancels obsolete work and prevents late results overwriting newer state. Setup must survive a setup, cleanup and setup sequence without duplicate resources. Never rely on an effect for server rendering. Keep server-only data access behind the server boundary and pass only permitted values across it.

# Review Checklist

Complete the [general review](../design-patterns.md#review-checklist) and [TypeScript style review](code-style.md#review-checklist).

- Confirm exact package, component, prop and type families, feature boundaries, public exports, runtime imports and service granularity.
- Trace each untrusted input through validation and exhaustive decisions. Check resource scope, duplicate registration, rejection, cancellation, late completion and disposal.
- Identify the owner of each rendered value, key, callback, context and subscription. Check hook order, dependencies, cleanup and server isolation.
