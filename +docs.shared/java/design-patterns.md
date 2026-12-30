# Design Patterns

This guide defines the mandatory Java-specific design patterns, structure, and naming conventions for Oceanias repositories. Use it whenever designing, restructuring, or reviewing Java classes, services, APIs, or architecture.

This is an extension, not a replacement. A Java design task must read the general `design-patterns.md` guide and this guide, and Java code must also follow `code-style.md` and `java/code-style.md`. The general guide's continuous-enforcement, forward-only and no-escape-hatch requirements apply here unchanged: identify the project type (API/library or module/plugin), structural shape, package roles and exact class-name family before writing, and apply the rules as each declaration is created. A changed structural, package or naming violation fails the task. Do not replace an established pattern merely because another design is technically valid.

# Annotated Contents

- [Naming And Organisation](#naming-and-organisation) - **Mandatory:** Naming priority and links to member spacing, accessor style and field naming.
- [Type Imports](#type-imports) - **Mandatory:** Import types and use simple names; fully qualified names only for same-name collisions.
- [Plugin Modules](#plugin-modules) - **Mandatory:** Traditional packages and their roles, hierarchical submodules, `common` versus root placement.
- [Tool Classes](#tool-classes) - **Mandatory:** Requirements for stateless `Tools` classes.
- [Utility Packages](#utility-packages) - **Mandatory:** Top-level `utility` package and its subpackages.
- [Domain-Specific Packages](#domain-specific-packages) - **Mandatory:** When a concept may have its own package.
- [Class Naming In Modules](#class-naming-in-modules) - **Mandatory:** Two-word minimum, sibling word-count families, inner types and `impl` packages for parent families.
- [Annotation Packages](#annotation-packages) - **Contextual:** Annotations are exempt from the two-word minimum.
- [Commands](#commands) - **Reference:** Lamp command-tree naming and layout.
- [API And Library Projects](#api-and-library-projects) - **Mandatory:** Capability-oriented structure without plugin-module packages.
- [Top-Level API-Like Packages In Plugins](#top-level-api-like-packages-in-plugins) - **Mandatory:** Project-level packages outside `module` and their API-style structure.
- [Source Sets](#source-sets) - **Mandatory:** Source sets follow local responsibilities.
- [Plugin Access And Audience APIs](#plugin-access-and-audience-apis) - **Mandatory:** Plugin singleton access and the `Audience`, `UUID` and `Player` boundary rules.
- [Nullable String Defaults](#nullable-string-defaults) - **Mandatory:** Use `Objects.toString(value, fallback)`.
- [Lombok](#lombok) - **Mandatory:** Narrowest annotation for mechanical constructors and accessors.
- [Singleton Services](#singleton-services) - **Mandatory:** Fluent static `get()` field form and order.
- [Review Checklist](#review-checklist) - **Mandatory:** Java-specific safety check after the general checklist.

# Naming And Organisation

Naming lengths are the highest-priority rule and cover both [binding parity](../code-style.md#binding-parity) and [Java method sectors](code-style.md#method-sectors). Package structure and class naming conventions with exact sibling word counts come second; keep the exact sibling word-count family for class names, and do not apply that type rule to bindings or methods.

Preserve meaningful member organisation. Apply [Java member spacing](code-style.md#types-and-members) without moving declarations to change their naming context. Follow [accessor style](code-style.md#accessor-style) for explicit APIs, [field naming](code-style.md#fields-and-constants) for generated APIs and [accessor usage](../code-style.md#accessor-usage) for repeated reads.

---

# Type Imports

Import Java types and refer to them by their simple names. Never use a fully qualified type name inline when an import can represent it.

Use a fully qualified type name only when a simple name cannot be imported unambiguously because another class with the same simple name is already used in that scope.

```java
import net.oceanias.opal.profile.Profile;
```

Use the imported type directly, as in `final Profile profile = profiles.get(player);`.

---

# Plugin Modules

Plugin projects own application state and are generally organised into domain modules.

Normal module code should **almost always** use the traditional packages:

```text
command
listener
service
core
data
meta
```

Other semantic packages such as `event`, `task`, `provider`, `dialog`, `menu`, `query`, `annotation`, and `tool` are valid when they genuinely fit.

Do not invent packages such as `engine`, `processor`, `system`, or `manager` when an established package already describes the role.

## Package Roles

### `core`

Contains important parts of the domain: central domain objects, abstractions, important state/data objects, constants classes, and other conceptual foundations.

A constants-only class may therefore naturally be:

```text
chat/core/ChatConstants.java
```

### `data`

Contains general data structures such as records, simple state holders, request/response objects, transport structures, and other ordinary data containers.

Do not put something in `data` merely because it has fields; important domain objects may belong in `core`.

### `meta`

`meta` is effectively the package for **top-level enums**.

Top-level enums do not belong in `data`. They should ordinarily use `meta`, with `core` reserved for cases where the enum is unusually fundamental to the domain.

Nested enums follow their top-level parent; the parent's purpose determines the package.

### `service`

Contains module services and service-like long-lived behaviour. Names ordinarily form a three-word family:

```text
ChatFilterService
ChatDataService
ChatControlService
```

#### Service Granularity

Follow the general [service granularity](../design-patterns.md#service-granularity) rules, including the 100-line folding threshold.

### `listener`

Contains listeners, ordinarily using three-word names:

```text
PlayerChatListener
PermissionRefreshListener
RootCommandListener
```

Follow the actual sibling family where one is already established.

### `command`

Contains commands naturally belonging to the module. Lamp commands are a special case and follow their dedicated command-tree rules instead of ordinary word-count conventions.

### `tool`

Contains stateless helper classes; the [Tool Classes](#tool-classes) section defines their requirements. Class names end in `Tools` and form a three-word family where the module supplies the first word:

```text
config/tool/ConfigNameTools.java
leaderboard/tool/LeaderboardStyleTools.java
```

Keep static helper operations out of domain packages, including `core`, `data`, `meta` and `service`. A constants-only class in `core` has no helper operations.

## Hierarchical Submodules

Hierarchical submodules let a large module be split by domain concern without inflating or duplicating class names; they are a tool for staying within the conventions, not an exception from them.

A module may split its package into hierarchical subpackages that repeat the module layout (`core`, `data`, `meta`, `service`, `command`, `listener`, `menu`, `task`, `dialog`, `election`, `provider`, `tool`, and similar roles). These are **purely hierarchical**. They are not Opal modules, they must not declare an `OpalModule`, and Opal never discovers them as lifecycle owners. Only the module class at the module root is an Opal module.

The subpackage groups one domain concern, and its own `core`, `data`, `meta` and `service` packages describe that concern. For example, a Sandbox module can have `sandbox/queue/service` and `sandbox/preset/data` without any `QueueModule` or `PresetModule`.

### Submodule Naming

Do not repeat the parent module name in classes inside a subpackage. The subpackage already establishes the domain, so a `Sandbox`-prefixed class inside `sandbox/queue` duplicates context and produces names such as `SandboxQueueService`. Use the hierarchical submodule as the effective prefix, not the parent module name.

The intended shape inside a hierarchical submodule is:

```text
[submodule][something][Service]
```

Name the class for the submodule concern and its role instead:

```text
freeplay/combat/service/CombatTagService.java
sandbox/queue/service/QueueControlService.java
sandbox/preset/service/PresetCatalogService.java
sandbox/kit/core/PersonalKit.java
```

`CombatTagService` is correct because `combat` is the submodule and `Tag` is the concern. `FreeplayCombatService`
repeats the parent module and drops the specific concern. Use the submodule as the effective module name when applying a prefix.

The `common` subpackage is the exception. Classes there are shared across subpackages and may keep the module
prefix so their ownership stays explicit, for example `SandboxPlayer`, `SandboxItems` or `SandboxCooldowns`.

### `common` And Root Placement

A module chooses one of two shapes:

- **`common` shape.** Cross-cutting classes live in `common/`, beside the module's hierarchical subpackages, when the
  shared concepts are not the module's primary domain.
- **Root-placed shape.** The module's central structures live directly at the module root, beside its hierarchical
  subpackages. Tide's `tide/module/data` is the reference: `DataBucket`, `DataMap`, `DataValue` and the other core
  data types sit at the module root even though `data` has subpackages, because they are the domain itself.

A module must not combine the two. Do not add `common/` while also keeping `core`, `data`, `meta` or `service` at
the module root. Pick the shape that matches the module and apply it consistently.

---

# Tool Classes

Stateless helper behaviour belongs in a module `tool` package, not in a domain package. A tool class is a deliberate exception to plugin-module instance design: it exists only to group static operations and the constants they need.

Tool classes are named with the module prefix and the `Tools` suffix, forming a three-word family:

```text
ConfigNameTools
LeaderboardStyleTools
SidebarObjectiveTools
```

A tool class must satisfy all of the following:

* it holds no instance state;
* it is never registered as an Opal component or singleton;
* it has no lifecycle;
* it declares no constructor, including no private no-argument constructor.

The implicit constructor is sufficient and the class is never instantiated. Do not add an explicit constructor merely to make the class "non-instantiable", and do not put static helpers in `core`, `data`, `meta`, `service`, or `manager`.

If the helper needs instance state, dependencies, lifecycle, or configuration, it is a service, not a tool. If the concept fits a single word and is general rather than module-specific, use a `utility/helper` class instead.

---

# Utility Packages

Projects that need stateless helpers with a broader, less module-specific purpose use a top-level `utility` package. `utility` is not a module: it must not contain Opal modules, components, services, or module layers such as `core`, `service`, `data`, or `meta`.

Structure `utility` like an API area and add only the subpackages its contents need:

```text
utility/helper
utility/data
utility/holder
```

`utility/helper` holds stateless helper classes whose name is a single word describing a broad domain:

```text
Visuals
Snapshots
Permissions
Players
```

If the concept fits one word, it is a helper. If it needs a more specific two-word or longer name, it is a module `tool` class named with the `Tools` suffix instead; do not force it into `utility`.

`utility/data` and `utility/holder` hold plain data structures and holders under their own naming family, for example `Cuboid`, or `OrderHolder` and `DescriptionHolder`.

Keep naming lengths consistent within each `utility` subpackage. Do not mix one-word and multi-word class names in the same subpackage merely because the package is shared.

Helpers follow the same stateless rules as [tool classes](#tool-classes).

---

# Domain-Specific Packages

A module may use a specific domain package when a concept does not naturally fit the traditional roles. Specialised subpackages provide flexibility to fit domain concepts while preserving package roles and naming families; they are not an escape from those conventions. This exception does **not** require multiple classes.

For example:

```text
module/filter/tokenizer/FilterTokenizer.java
```

`FilterTokenizer` has a distinct stateful identity and is clearer as a tokenizer than when forced into `core` or `data`. A one-class `tokenizer` package is valid.

Packages such as `handle`, `resolver`, `router`, `query`, `schema`, or `source` may likewise be appropriate when they describe a genuine domain concept.

Use the traditional packages first when they fit, and do not create extra categories merely to classify implementation details more finely.

---

# Class Naming In Modules

Ordinary top-level classes inside plugin modules **MUST contain at least two words**. The only known exception is annotations.

Class-name length is mandatory family structure. Before introducing or intentionally renaming a class, determine the exact word-count family used by sibling classes in the same role and preserve it. Do not add or remove words because a different name feels clearer in isolation.

Typical conventions are:

```text
data        -> ordinarily 2 words
core        -> ordinarily 2 words
meta        -> ordinarily 2 words
listener    -> ordinarily 3 words
service     -> ordinarily 3 words
command     -> Lamp command-tree convention
```

These are enforced naming families. A particular `data` package may consistently use three-word names while another uses two, but a class inside either package must match its actual sibling family.

Apply the general [type and module naming](../design-patterns.md#type-and-module-naming) rules: conform every new or intentionally renamed class to its intended sibling family exactly, and do not shorten or lengthen it independently. Domain-specific packages such as `tokenizer` or `handle` still require a deliberate, uniform class-name word count, and the module-wide minimum of two words always applies to non-annotation top-level classes.

## Inner And Nested Class Naming

Apply [inner and nested type naming](../design-patterns.md#inner-and-nested-types) to Java classes, interfaces, records and enums. The top-level module minimum does not apply to nested types.

## Parent And Implementation Packages

A parent contract and its implementations belong in their own package rather than being split across general role packages. The parent type sits at the package root and every implementation lives in an `impl` subpackage beside it:

```text
module/effect/PresetEffect.java
module/effect/impl/BackgroundEffect.java
module/effect/impl/MarkerEffect.java
module/effect/impl/NoneEffect.java
```

Do not place the parent in `core` while putting its implementations in a separate sibling `impl` package, and do not scatter a parent's implementations through the package that consumes them.

Name every implementation after the parent contract's final word:

```text
PresetEffect  -> BackgroundEffect, MarkerEffect, NoneEffect
PresetEntry   -> StaticPresetEntry, DynamicPresetEntry
```

The final word alone is normally sufficient because the parent already establishes the domain. When that word would be too vague in isolation, use the parent's final two words instead. Choose one shape and apply it to the whole family; never mix suffix shapes within a parent's implementations.

The implementation owns its own type or token. A parent service or registry must not name, construct, or map concrete implementations itself. Each implementation declares the value it represents and registers itself through the parent type's inherited lifecycle hook, so adding a new implementation never requires editing the service. This convention is mandatory, not a stylistic preference.

The parent MUST satisfy the framework's lifecycle contract, as the general [parent and implementation families](../design-patterns.md#parent-and-implementation-families) rule requires. An abstract class or interface that declares `register$<Parent>` but does not implement the framework's component/provider type is not managed by the framework; its hook never runs and every implementation silently stays unregistered. The concrete implementations must not repeat the provider contract or duplicate the parent's hook in an `onRegister` method. They declare only `@Autoload` and their own identity/behaviour. Do not add `implements OpalProvider` to each implementation.

Prescribed component hooks follow the [institutional lifecycle rule](code-style.md#method-sectors). Ordinary overrides and flexible callbacks still supply local naming context.

---

# Annotation Packages

Annotations are exempt from the module two-word minimum.

A root annotation may be one word:

```text
module/autosync/annotation/Autosync.java
```

More specialised annotations may be grouped into a meaningful subpackage:

```text
module/autosync/annotation/Autosync.java
module/autosync/annotation/modifier/AutosyncDeepConfig.java
module/autosync/annotation/modifier/AutosyncMutedScope.java
module/autosync/annotation/modifier/AutosyncParentType.java
module/autosync/annotation/modifier/AutosyncParentTypes.java
module/autosync/annotation/modifier/AutosyncRouteContext.java
module/autosync/annotation/modifier/AutosyncRouteType.java
```

This keeps the one-word root annotation separate from the consistent three-word modifier family.

---

# Commands

Lamp commands follow the command tree rather than ordinary module word-count rules.

Typical names are:

```text
AdminCommand
AdminKitSubcommand
KitCreateSubcommand
ArenaGroupSubcommand
ArenaGroupCreateSubcommand
```

The filesystem mirrors the hierarchy:

```text
command/admin/AdminCommand.java
command/admin/sub/kit/AdminKitSubcommand.java
command/admin/sub/kit/sub/KitCreateSubcommand.java
```

The dedicated Lamp command structure guide is authoritative for command naming, nesting, annotations, and split thresholds.

---

# API And Library Projects

API/library projects use a looser capability-oriented structure. Do not force them into plugin-module packages such as `core`, `data`, or `service`. The abstraction hierarchy itself is the structure; see the general [API and library projects](../design-patterns.md#api-and-library-projects) guidance. Typical packages are `net.oceanias.opal.listener`, `net.oceanias.opal.location` and `net.oceanias.opal.time`, and abstractions may form deeper structures such as `platform/config` with `platform/config/impl`.

---

# Top-Level API-Like Packages In Plugins

Plugin projects may also contain exceptional project-level packages outside `module`, for example:

```text
net.oceanias.tide.command
net.oceanias.tide.component
net.oceanias.tide.configuration
net.oceanias.tide.datastore
net.oceanias.tide.hook
net.oceanias.tide.platform
net.oceanias.tide.setting
```

Follow the general [top-level infrastructure](../design-patterns.md#top-level-infrastructure) criteria; these packages are **not** simply for anything shared across modules. For example, modules may contain many actual command implementations, making a top-level collection of all commands unwieldy. Configurations and datastores are usually far fewer and benefit from an authoritative, easy-to-find location. A few component conditions do not justify an entire component module, while hooks and platform abstractions may not fit the module model at all.

Do not use top-level placement as an escape hatch from module conventions.

Once an area legitimately belongs at the top level, structure it like an API rather than pretending it is a module:

```text
command/annotation
command/exception
command/lamp
command/parameter
command/parameter/factory
```

For example:

```text
ParameterException

LampCommand
LampPermission
LampPlanner
LampRegistration
LampSubcommand
LampSupport

PlayerSessionParameter
PlayerTargetParameter
ServerFlagParameter
ServerGroupParameter
ServerNodeParameter

EnumClassFactory
ServerTargetFactory
```

Do not artificially introduce `command/core`, `command/data`, or `command/service` merely because the containing project is a plugin.

---

# Source Sets

Source sets such as `core`, `bukkit`, and `velocity` should follow their local responsibilities.

Preserve conceptual symmetry where natural, but do not create packages or classes merely to make source-set trees visually identical.

---

# Plugin Access And Audience APIs

## Plugin Singleton Access

Prefer the current plugin singleton over Bukkit's static `Bukkit` class when both provide the required operation. Plugin-owned access preserves the active plugin and platform context explicitly.

```java
TideBukkit.get().getServer().getPlayer(uuid);
```

Use the static Bukkit API only when the plugin singleton does not expose an equivalent operation or an external API specifically requires the Bukkit entry point.

## Multiplatform Audience Boundaries

**This is a strictly enforced, prioritised rule for `core` modules. It is not optional and not subject to convenience or minimal-diff reasoning.** New or intentionally changed `core` code must expose Adventure's `Audience` at every user-facing boundary that takes a player identity. Do not introduce a public `core` method that accepts a player-identity `UUID` without also providing the `Audience` boundary when the operation is reachable from user-facing code. A `UUID`-only player-identity public method in a `core` module is non-compliant, and the work is unfinished until the `Audience` overload exists.

In the `core` source set of a multiplatform project, use Adventure's `Audience` for user-facing method boundaries instead of Bukkit `Player`, Velocity `Player`, or another platform-specific audience type. Platform-specific types must not leak into core APIs.

A purely internal operation may expose only a `UUID` method when identity is all it needs. This is the only permitted `UUID`-only case: identity-based behaviour that is not a user-facing boundary and is not reachable from user-facing code.

```java
public void refresh(final UUID uuid) {
    // Update identity-owned state.
}
```

When the operation is also called from user-facing code, add an `Audience` overload so callers can pass the audience directly rather than extracting a UUID themselves. Resolve its identity through Opal and delegate to the UUID implementation:

```java
public void refresh(final Audience audience) {
    refresh(OpalPlugin.get().identity().getUuid(audience));
}

public void refresh(final UUID uuid) {
    // Update identity-owned state.
}
```

Keep the UUID method as the canonical implementation when the behaviour is identity-based. The `Audience` overload is an ergonomic boundary, not a second implementation, and it is required even when a `UUID` method already exists.

The following cases remain legitimately `UUID`-only and do not require an `Audience` overload:

- The parameter is not a player identity at all, such as a server, node, region, group, flag, bar, ticket, or operation id.
- The target player may be offline, so no `Audience` can represent them, such as ignore lists, whitelist membership, gift totals, name/uuid resolution, disguise persistence, or leaderboard data.
- The operation is a data-layer or query primitive consumed directly with `UUID`, such as cache accessors, `of(UUID)` factories, or query builders.
- The `UUID` arrives from a network, Redis, or cross-node payload rather than a local audience, such as handoff, transfer, or claim operations.
- A single `viewer`/`target` pair: only the `viewer` is converted to `Audience`; the `target` remains a `UUID`.

Outside these cases, a `core` module must not add or retain a player-identity `UUID`-only public method.

In Bukkit- or Velocity-facing code, also provide a platform `Player` overload when menus, listeners, commands, or other UI-facing callers naturally hold one. Delegate that overload to the canonical `UUID` or `Audience` path instead of duplicating behaviour:

```java
public void refresh(final Player player) {
    refresh(player.getUniqueId());
}
```

Place Bukkit and Velocity `Player` overloads only in their respective platform source sets or platform-specific APIs. If the authoritative service lives in `core`, keep its `UUID` and `Audience` methods there and add the matching `Player` convenience boundary in the appropriate Bukkit- or Velocity-facing class.

Do not add every platform `Player` overload mechanically. For `core` boundaries the `Audience` overload is mandatory, not optional. Platform-specific overloads are added when they remove identity-conversion boilerplate from real user-facing callers while preserving one canonical implementation.

## Single-Platform Boundaries

The same overloading rule applies inside a single-platform source set such as `bukkit` or `velocity`. Because these source sets are not cross-platform, use the platform's own player type directly at user-facing boundaries instead of a player-identity `UUID`:

- `org.bukkit.entity.Player` in `bukkit`.
- `com.velocitypowered.api.proxy.Player` in `velocity`.

Keep the `UUID` method as the canonical implementation and add a `Player` overload that delegates through `player.getUniqueId()`. A player-identity `UUID`-only public method in a platform source set is non-compliant whenever the operation is reachable from user-facing code, and callers that already hold the platform player must use the `Player` overload rather than extracting the UUID themselves.

```java
public void refresh(final Player player) {
    refresh(player.getUniqueId());
}

public void refresh(final UUID uuid) {
    // canonical implementation
}
```

The same exemptions listed above apply: non-player ids, offline targets, packet/network-payload keys, and the `target` half of a viewer/target pair remain `UUID`. Do not add a `Player` overload that has no real platform player caller.

---

# Nullable String Defaults

When selecting between a nullable `String` and a fallback `String`, use `Objects.toString(value, fallback)` instead of an equivalent null-check ternary.

```java
return Objects.toString(prefix, "");
```

This convention applies when the non-null result is the same `String` being checked and the other result is the fallback. It does not apply when the branches perform different computation or when the selected value is not a `String`.

Do not introduce a local solely for null selection. A single read can stay inline.

```java
return Objects.toString(System.getenv(key), "");
```

Existing locals may be inlined when their only purpose is the null-default expression and doing so does not duplicate evaluation or change behaviour.

---

# Lombok

Use Lombok where it cleanly replaces mechanical boilerplate and matches the intended class semantics.

Select `@RequiredArgsConstructor` or `@AllArgsConstructor` according to which fields callers must supply.

```java
@RequiredArgsConstructor
public final class ChatFilterService {
    private final FilterRepository repository;
}
```

Use `@Getter` and `@Setter` for ordinary field accessors instead of manually implementing trivial accessors.

Check effective accessor configuration, including `@Accessors` on fields and enclosing types and methods inherited from superclasses. A nested configuration with `@Getter` may expose `invalidSyntax()` through an enclosing `@Accessors(fluent = true)`. Check which type generates each method. The [generated accessor exception](code-style.md#fields-and-constants) concerns the field spelling required for the API. The field remains part of its naming domain.

Use the narrowest Lombok annotation that accurately describes the class. Do not use a broader annotation merely because it is shorter. For example, do not use `@Data` when only `@Getter` or a constructor is required.

Explicit constructors and accessors remain appropriate when they contain validation, transformation, side effects, unusual visibility, or other behaviour beyond boilerplate.

---

# Singleton Services

Use the [shared object criteria](../design-patterns.md#shared-objects-and-singletons) for services, managers, registries, configurations and other long-lived objects. Expose a singleton through fluent static `get()`. Put both annotations directly on the field. Place it before constants in new classes and when intentionally changing those declarations. Leave unrelated legacy order alone.

```java
public final class ServerGroupService {
    @Getter
    @Accessors(fluent = true)
    private static final ServerGroupService get = new ServerGroupService();

    private static final int MAX_RETRY_ATTEMPTS = 3;
    private static final Duration INITIAL_RETRY_DELAY = Duration.ofSeconds(1L);
}
```

The field spelling generates `ServerGroupService.get()`. The lone field inherits odd parity from the following retry constants despite the required blank line. The generated method supplies no source-level method context.

Short-lived, event-driven or independently registered objects generally need no singleton. Commands normally expose instance-independent behaviour statically, as in `ExampleCommand.refresh(player)`.

---

# Review Checklist

Before finishing structural or API work, verify every name and structure introduced or intentionally changed by the task, in addition to the general review and rules in `design-patterns.md`. This checklist is a safety check only; the rules must already have been applied while writing. It is not an instruction to audit or normalise every declaration in touched files:

- Use the general and Java code style guides for binding groups, method sectors, framework participation, accessor style and vocabulary.
- Import types and use simple names unless a same-name collision prevents it.
- Plugin-module code uses traditional packages wherever they naturally fit. `core` contains important domain concepts; `data` contains general data; top-level enums use `meta` unless `core` clearly makes more sense.
- Ordinary module classes have at least two words; annotations are the one-word exception. Class names match the exact word-count and vocabulary shape of their intended sibling family.
- A parent contract and its implementations have their own package, with the parent at the package root and implementations under `impl`; implementation class names are suffixed with the parent's final word or, only when that is too vague, its final two words.
- A service never names, constructs, or maps concrete implementations; each implementation declares its own type and self-registers through the parent type's inherited lifecycle hook. The parent type actually implements the framework's component/provider contract required for inherited hooks to run, and no implementation duplicates the hook or re-declares the provider contract.
- Keep institutional registration hooks on the owning type and preserve the names required by the framework.
- Domain-specific packages have a genuine domain reason; one-class packages are allowed.
- Stateless helper behaviour lives in the module `tool` package, in a `Tools`-suffixed class, or in a top-level `utility/helper` class when the concept is general and fits one word. Static helper operations stay out of `core`, `data`, `meta` and `service`. Tool and helper classes hold no instance state, are not registered as components or singletons, and declare no constructor, including no private no-argument constructor.
- `utility` is structured like an API area without module layers, and naming lengths stay consistent within each of its subpackages.
- Lamp commands follow the dedicated Lamp structure.
- API projects and legitimate top-level plugin infrastructure use capability/API-style structure rather than fake module layers. Source sets follow local responsibilities.
- Plugin-owned operations prefer the current plugin singleton over Bukkit's static API when an equivalent is available.
- Multiplatform core APIs use `Audience` for user-facing boundaries, resolve UUIDs through `OpalPlugin.get().identity().getUuid(audience)`, and keep platform-specific audience types out of core.
- Every new or intentionally changed `core` public method that takes a player-identity `UUID` also exposes an `Audience` overload that delegates to the canonical `UUID` implementation; a `UUID`-only player-identity `core` boundary is non-compliant.
- The only permitted `UUID`-only cases are non-player ids, offline targets, data-layer/query primitives, cross-node payloads, and the `target` half of a `viewer`/`target` pair.
- New or changed `bukkit`/`velocity` public methods that take a player-identity `UUID` also expose a platform `Player` overload that delegates through `player.getUniqueId()`, and callers holding a player use that overload. Bukkit- and Velocity-facing APIs provide their respective `Player` overloads when UI callers naturally hold a player, with overloads delegating to one canonical implementation.
- Lombok is used for mechanical constructors and accessors where appropriate, with the narrowest annotation that fits. Enclosing accessor configuration and inherited methods are checked when determining the generated API.
- Unrelated pre-existing inconsistencies were left untouched unless normalisation was explicitly in scope.

Every name and structure introduced or intentionally changed by the task must satisfy the rules above. A technically valid, pragmatic, idiomatic, or personally preferred alternative is not sufficient reason to violate an established repository pattern. Unchecked current-work naming parity or naming-length violations mean the work is unfinished; unrelated legacy violations do not expand the task.
