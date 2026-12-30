---
must-read: true
---

# Design Patterns

This guide governs design, structure and naming in every language. Apply [general style](code-style.md) and the corresponding style and design extensions for [Go](go/design-patterns.md), [Java](java/design-patterns.md), [Kotlin](kotlin/design-patterns.md), [Python](python/design-patterns.md), [TypeScript](typescript/design-patterns.md). Each extension applies only to its own language.

These conventions **MUST be obeyed** literally and completely when creating, refactoring or reviewing code. There is no pragmatism, convenience, readability, framework-fashion or personal-judgement escape hatch. A technically valid design that violates repository structure or naming is incorrect.

## Mandatory Continuous Enforcement

- Before writing, identify the project type, structural style, package roles, type-name families and hierarchy. Apply them to every new or intentionally changed declaration as you create it. Do not debate, improvise or defer them to a final review: any new or intentionally changed structural, package or naming violation fails the task.
- API and library projects MUST follow API rules and capability-oriented structure. Application, plugin and module projects MUST follow module structure, package roles and hierarchical submodule rules. Never mix project shapes, force module packages onto APIs, flatten module submodules or use structural exceptions as escape hatches.
- Type and module names MUST match their exact sibling word count and vocabulary family. Nested types, package placement, helper roles and implementation families follow their language's mandatory structure.
- Enforce forward only. Touching a type, file or module neither permits nor obliges normalising unrelated pre-existing inconsistencies; leave them untouched unless normalisation is explicitly in scope.

# Naming Priority

Naming lengths come first: [binding parity](code-style.md#binding-parity) for variables, parameters and fields including constants, and [sector parity](code-style.md#function-and-method-sectors) for functions and methods. Both apply equally while restructuring. Package structure, type naming conventions and exact word counts come second. [Identifier vocabulary](code-style.md#identifier-vocabulary) applies throughout.

# Convention Priority

For structure, type and module names, identify the intended convention in this order.

1. A dominant or clearly intentional family in the same type or module.
2. Sibling types in the same package or directory.
3. The surrounding module.
4. This guide's defaults.

Preserve deliberate local families. Do not reorganise code to obtain a different naming context.

# Naming Symmetry

Enforce symmetrical type families. Stable prefixes such as `Chat`, `Disguise` or `Discord` can make a module read as one family.

```text
ChatFilterService
ChatDataService
ChatControlService

ChatMessage
ChatControls
ChatReply
```

A package or module may use coherent asymmetry only as a complete, deliberate family whose deviation is systematic, such as:

```text
CommandInput
CommandRule
CompiledState
GroupMatcher
RuleCandidate

CommandExecuteListener
PermissionRefreshListener
RootCommandListener
TabCompleteListener
```

Apply the deliberate shape to every new or intentionally renamed type in that family. An isolated misfit is never a template. Module-wide symmetry is useful when natural, but package-level coherence wins when repeating the module name makes the vocabulary worse.

# Type And Module Naming

Before introducing or intentionally renaming a type or module, determine the exact word count and vocabulary family of sibling declarations in the same role and conform exactly. Do not add or remove words because a different name feels clearer in isolation. Longer names, such as `FfaJoinRequest` and `FfaJoinResponse`, are correct only when the whole relevant family requires that length. Domain-specific packages still require a deliberate, uniform naming family.

## Inner And Nested Types

This applies to named nested types, including classes, records, interfaces and enums. By default an inner type uses one fewer word than its enclosing type, with a minimum of one.

```text
ChatFilterService       3 words
    RuleEntry           2 words
        EntryState      2 words
    RuleLookup          2 words

FilterTokenizer         2 words
    Token               1 word

Tuple                   1 word
    Entry               1 word
```

Every inner type declared directly inside one type must use the same word count; this consistency takes precedence over the default. Deviate from outer-minus-one only when the derived count would not be descriptive enough, then use the chosen count for every inner type there. A type nested inside an inner type normally matches its immediate parent's word count rather than continuing to decrease.

# Project Structure

Application and plugin projects own runtime state and are generally organised into domain modules. Library and API projects expose reusable capabilities and are generally organised around them. Do not force one style onto every project.

- Prefer the meaningful module roles a repository already uses. Do not invent vague categories such as `engine`, `processor`, `system` or `manager` when an established module describes the responsibility, or extra categories merely to classify implementation details more finely.
- Use a domain-specific module when a concept genuinely does not fit an established role. A one-concept module is valid when the concept itself warrants the category.
- When a concept legitimately belongs outside the module structure because it is project-level, authoritative or infrastructure-like, organise it deliberately rather than forcing it into an artificial module.
- Hierarchical submodules and specialised subpackages are the flexibility mechanism for staying inside these conventions, never optional and never an excuse for exceptions. Use them to give a domain concern its own home while preserving package roles, family names and word counts, without inflating, flattening or inventing type names.

# Parent And Implementation Families

For a fixed implementation family, each implementation owns its identity and behaviour. One family-owned path controls registration and cleanup. A consuming service must never enumerate, construct or map concrete implementations. Keep selection and dependency construction at the lifecycle boundary.

**Managed inheritance.** Java and Kotlin registered families require a single inherited registration hook on the parent. The parent MUST implement the framework's recognised component or provider contract. Each implementation self-registers through that hook without duplicating it or re-declaring the lifecycle contract. Preserve prescribed names and the language's sector rules. If registration fails, repair the parent contract first. Never add manual registration, a second service or a fallback list.

**Explicit composition.** For Go, TypeScript and Python use the language guide's composition rules. Supply dependencies at the owning entry point and centralise any required registration against the contract. Never introduce inheritance, reflection, automatic discovery, import effects or global state to simulate a managed hook.

# Service Granularity

Do not create a service for every small responsibility. A prospective service below 100 lines should normally be folded into an existing service in the same module and source set. A small standalone service is justified only when:

* it is the only service in that module for that source set;
* it has a genuinely distinct responsibility that existing services do not own;
* it owns separate important state or lifecycle;
* folding it into an existing service would mix unrelated concerns.

Do not apply these exceptions permissively. Loose relation to the module, different dependencies, cleaner reading in isolation, convenience or size alone never justify a separate service. When in doubt, extend the existing service and keep its API coherent. Granularity is about responsibility, not line count: a large service may remain one service.

# API And Library Projects

API and library projects use a looser capability-oriented structure, such as `net.oceanias.opal.listener`, `.location`, `.reflect` and `.time`. Do not force application-module packages onto them. Abstractions may form deeper structures, where the abstraction hierarchy itself is the structure:

```text
platform/config
platform/messaging
platform/scheduler

platform/config/impl
platform/messaging/impl
platform/scheduler/impl
```

# Top-Level Infrastructure

Application projects may contain exceptional project-level areas outside their ordinary modules. Top-level placement is appropriate when the concept is naturally authoritative or project-level, does not fit the module model, benefits materially from direct discoverability, has low enough cardinality to remain accessible, would make an artificial module, has its obvious module name occupied by another domain, or is inherently infrastructure-like. Do not use it merely for anything shared across modules or as an escape hatch from module conventions.

Structure a legitimate top-level area as an API or infrastructure area. Do not introduce `core`, `data` or `service` layers inside it merely because the containing project is an application.

# Shared Objects And Singletons

Identify who creates, borrows and releases each dependency. Share an instance only across consumers with a compatible lifetime. Short-lived, event-driven and independently registered objects generally need independent ownership. Global access is restricted to genuine shared long-lived objects where the language and framework support it. Follow the [Java singleton form](java/design-patterns.md#singleton-services) and [Kotlin ownership rules](kotlin/design-patterns.md#ownership-and-placement). Go, TypeScript and Python use explicit scoped ownership.

# Stateless Helpers And Tool Classes

Stateless operations belong with their domain or an independent reusable capability. They own no runtime state, configuration or lifecycle. Use package or module functions in Go, TypeScript and Python. Never introduce a type solely to host them.

The following placement and class rules govern Java and Kotlin, including [Kotlin top-level placement](kotlin/design-patterns.md#ownership-and-placement).

- **General helpers** not tied to one module belong in a top-level `utility` package. It is not a module, so it does not use `core`, `service`, `data` or `meta` as module packages. Structure it like an API area with the subpackages its contents need, such as `utility/helper`, `utility/data` or `utility/holder`. Keep naming lengths consistent within each subpackage.
- **Helper classes** in `utility/helper` cover a broad domain and use a single-word name, such as `Visuals`, `Snapshots` or `Permissions`. A stateless concept that fits one word belongs here.
- **Tool classes** cover a more specific concept that does not fit a single word and end in `Tools`, for example `SidebarObjectiveTools`. Projects using the module design place module-scoped stateless behaviour in the module's `tool` package, never in `core`, `data`, `meta`, `service` or `manager`.

Tool and helper classes exist only for static, stateless operations and the constants they need. They must not hold instance state, be registered as a component or singleton, be a service or declare a constructor, including a private no-argument one. Behaviour needing state, lifecycle, dependencies or configuration belongs in a service.

# Review Checklist

Before finishing structural or API work, verify every name and structure the task introduced or intentionally changed against the rules above, including imposed names and their neighbours. This is a safety check, not a substitute for applying the rules while writing or an instruction to audit untouched declarations. Unchecked naming violations in current work mean the work is unfinished.

Also complete each applicable language review for [Go](go/design-patterns.md#review-checklist), [Java](java/design-patterns.md#review-checklist), [Kotlin](kotlin/design-patterns.md#review-checklist), [Python](python/design-patterns.md#review-checklist), [TypeScript](typescript/design-patterns.md#review-checklist).
