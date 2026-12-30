# Design Patterns

These rules are mandatory for Kotlin design, implementation, refactoring and review in `.kt` and `.kts` files, including Gradle Kotlin DSL scripts. Read [general design patterns](../design-patterns.md), [general code style](../code-style.md) and [Kotlin code style](code-style.md). This extension inherits every general responsibility, decomposition, complexity, lifecycle and naming requirement.

Apply the rules literally to new, generated and intentionally changed code. A shorter expression, compiler-generated API or idiomatic alternative cannot excuse a violation. Preserve unrelated legacy code unless normalisation is explicitly requested.

Compliance is release-blocking and continuous, as the general guide requires: identify the project type, structural shape, package roles and exact class-name family before writing, and apply the rules as each declaration is created. Naming lengths ([binding names](code-style.md#binding-names) and [function-sector parity](code-style.md#function-sectors)) remain the highest priority, then package structure and class naming with exact word counts.

---

# Annotated Contents

- [Ownership And Placement](#ownership-and-placement) - **Mandatory:** Choosing the owner: top-level declarations, tools, objects and companions.
- [Construction And Domain Models](#construction-and-domain-models) - **Mandatory:** Constructors, data classes, sealed hierarchies and type aliases.
- [Properties And State](#properties-and-state) - **Mandatory:** Property syntax, backing properties, delegation, `lazy` and `lateinit`.
- [Null Safety](#null-safety) - **Mandatory:** Absence in the type, Elvis guards and `!!`.
- [Functions And API Boundaries](#functions-and-api-boundaries) - **Mandatory:** Defaults, extensions, operators, scope functions and Java interoperability.
- [Structured Concurrency](#structured-concurrency) - **Mandatory:** Scopes, ownership of long-lived work and cancellation.
- [Scripts And Gradle](#scripts-and-gradle) - **Mandatory:** Script ownership and evaluation order.
- [Review Checklist](#review-checklist) - **Mandatory:** Kotlin safety check after the general review.

# Ownership And Placement

Choose the owner before choosing a Kotlin declaration form. Follow [project structure](../design-patterns.md#project-structure), [service granularity](../design-patterns.md#service-granularity) and [type families](../design-patterns.md#type-and-module-naming). Preserve sibling vocabulary and exact word counts, including the nested type rules.

Use hierarchical submodules and specialised subpackages to isolate domain concerns or specialised concepts instead of distorting class names or flattening family structure; they never relax the conventions.

* A top-level function or property is appropriate when its package and file express its real ownership. Keep domain work with its module and reusable capabilities with their API. File scope grants no exception for project-level infrastructure or shared mutable state.
* Apply [helper and tool placement](../design-patterns.md#stateless-helpers-and-tool-classes) to stateless functions, including extensions. Keep module tools in `tool` and broad helpers in `utility/helper`. Preserve the local naming family. Do not manufacture utility classes or singleton objects to contain free functions.
* Use an `object` for genuine singleton ownership under the [shared object criteria](../design-patterns.md#shared-objects-and-singletons). Account for the instance lifetime, retained references, concurrency and shutdown. A request, listener or separately registered component with independent state needs its own lifetime.
* Use a companion for behaviour or state that belongs to the enclosing type, such as a factory enforcing its invariants. Keep instance work on the instance. Do not duplicate a companion operation with a top-level forwarding function.

An extension, delegate, lambda or file split must never hide dependencies or evade service boundaries. Keep state, configuration and lifecycle with their responsible owner. Extract cohesive operations when complexity warrants it. Do not create artificial wrappers to satisfy line length or naming.

---

# Construction And Domain Models

Prefer a primary constructor. Declare inputs as constructor properties when they are retained as such. Keep transient construction inputs as parameters. Use property initialisers and `init` blocks for real derivation and validation. Preserve their textual execution order and avoid exposing a partly initialised receiver. Use secondary constructors for genuinely distinct construction paths or required contracts. Do not duplicate assignments and accessors that Kotlin supplies.

## Values And Identity

Use a data class when the model has value semantics and the primary constructor properties describe its value. Review equality, hashing, copying, destructuring and textual output together. Body properties are excluded from those generated value operations. A generated copy is shallow. Avoid mutable hash keys, unintended shared state and exposing sensitive values in generated output.

```kotlin
data class ScoreRange(val minimum: Int, val maximum: Int) {
    init {
        require(minimum <= maximum)
    }

    operator fun contains(score: Int): Boolean = score in minimum..maximum
}
```

Construction and copying validate the bounds. The membership operator expresses the domain question directly. Do not handwrite boilerplate duplicating generated behaviour. Prefer an ordinary class when identity, a changing lifecycle or controlled construction conflicts with value semantics.

## Closed Hierarchies

Use a sealed interface for a closed set of alternatives sharing a contract. Use a sealed class where they also need shared construction, state or implementation. Use an enum for a fixed set of named instances and an object for a unique stateless alternative. Prefer exhaustive `when` expressions without a catch-all when every known alternative needs its own decision and the compiler can establish exhaustiveness.

```kotlin
sealed interface LookupResult {
    data class Found(val name: String) : LookupResult

    object Missing : LookupResult
}

fun describeResult(result: LookupResult): String {
    return when (result) {
        is LookupResult.Found -> result.name
        LookupResult.Missing -> "Unknown"
    }
}
```

Keep direct sealed subtypes within Kotlin's package, module and applicable source-set restrictions. Choose an open contract when external implementations must be possible. Preserve the [inherited lifecycle contract](../design-patterns.md#parent-and-implementation-families) for registered families. Exhaustive matching on a result never authorises a registry to enumerate, instantiate or manually register its implementations.

## Type Aliases

Use a type alias for a meaningful domain concept or substantial recurring type complexity, including callback shapes. An alias introduces no distinct type, validation or runtime boundary. Use a real domain type when values must be kept distinct. Never add aliases solely to hide a long line or evade naming.

---

# Properties And State

Prefer property syntax for actual Kotlin properties and appropriate Java synthetic properties. Preserve established method APIs. Keep actions, expensive requests and operations with significant side effects explicit. Do not invent extension properties to disguise methods.

Use a computed getter for a derived value that must reflect the current state. Restrict setters where mutation belongs to the owner. Introduce a [backing property](code-style.md#binding-names) only for a real distinction such as internal mutable storage exposed through a read-only interface.

```kotlin
class MemberRegistry {
    private val _members = mutableSetOf<String>()

    val members: Set<String>
        get() = _members

    fun register(name: String): Boolean = _members.add(name)
}
```

This exposes a live view. Use a copy when callers need a snapshot. Prefer read-only collection interfaces when mutation through that binding is unnecessary, mutable interfaces when mutation is intentional and appropriate Kotlin factories for both. Neither a read-only interface nor `val` guarantees deep immutability. Preserve order, duplicates, element sharing and [meaningful data rows](code-style.md#lists-and-calls).

Apply [repeated accessor extraction](../code-style.md#accessor-usage) to Kotlin, synthetic, extension and delegated properties. Extract genuinely repeated equivalent reads in the narrowest suitable scope. Preserve separate observations around mutation, callbacks or suspension. Account for getter and delegate work, exceptions and timing.

## Delegation And Initialisation

* Use `by` when an actual delegate owns storage, lookup, observation or initialisation policy. Check when the delegate is created, which receiver it captures and what each read or write does. Preserve property names used as external keys.
* Use `lazy` for meaningful deferred initialisation when one retained result suits the owner's lifetime. Check first-access cost, thread safety, possible repeated initialisation after failure and publication semantics. Do not defer mandatory startup validation merely for convenience.
* Reserve `lateinit` for necessary delayed initialisation of an eligible non-null mutable property, such as framework injection before first use. Establish who initialises it and which paths can read it. Prefer construction for required dependencies and explicit nullable or domain state for genuine absence. Never use `lateinit` to conceal an uncertain lifecycle.

---

# Null Safety

Represent absence in the type. Prefer a straightforward safe call for an optional operation and an Elvis expression for a simple fallback or unconditional exit. Use stable smart casts instead of redundant casts or duplicate bindings.

```kotlin
fun sendGreeting(names: Map<Int, String>, id: Int, send: (String) -> Unit) {
    val name = names[id] ?: return

    send("Welcome, $name")
}
```

When rejection needs logging, cleanup or other procedural work, use an explicit braced guard. Do not bury it inside an Elvis `run` block. Preserve whether a null result came from an absent receiver or from the operation itself.

Avoid `!!` unless a genuine invariant exists and a better representation is unavailable. Prefer constructor validation, `requireNotNull` for invalid arguments or `checkNotNull` for invalid state where those contracts are correct. Each can change the exception type, message or timing. Never substitute one mechanically. Preserve platform nullability, evaluation count, smart-cast stability and short-circuit behaviour.

---

# Functions And API Boundaries

Prefer defaults for optional arguments that share one operation. Keep overloads for distinct semantics, Java callers and existing compatibility obligations. Preserve parameter names used by named callers, default evaluation timing and overload selection. See [call layout](code-style.md#lists-and-calls).

Use extensions for cohesive operations naturally expressed on the receiver. Keep dependencies and ownership visible. Extension dispatch depends on the declared receiver type and a compatible member takes precedence. Check imports, local extensions, implicit dispatch receivers and shadowing before moving an operation. Extension properties need genuine property semantics and cannot own a backing field.

Use operators only when the conventional meaning and expected effects hold, such as membership in a range. Preserve equality, indexing, ordering and mutation contracts. Do not turn unrelated actions into arithmetic or invocation syntax. Use established meaningful infix APIs where they read clearly. Avoid unnecessary custom infix functions.

## Scope Functions

Select a scope function only when its binding and result make a cohesive operation clearer.

| Function | Context | Result | Appropriate use |
|---|---|---|---|
| `apply` | Receiver | Original object | Configure one object through related writes and calls. |
| `also` | Named argument | Original object | Perform a clear side effect while retaining the value. |
| `let` | Named argument | Lambda result | Transform a value or use a non-null value in a bounded scope. |
| Extension `run` | Receiver | Lambda result | Compute a value using related receiver operations. |
| `with` | Receiver supplied as argument | Lambda result | Group related operations on an existing object. |

Non-extension `run` supplies a scope without introducing a receiver. Prefer a direct safe call to a null-safe `let` that only calls the same operation. Avoid deep nesting, ambiguous ownership and chains whose result or transfer target is hard to follow. Use [named parameters and receiver rules](code-style.md#lambdas-and-references). Preserve inline behaviour and labelled or non-local returns.

## Java Interoperability

Preserve Java-facing and Kotlin-facing contracts, including visibility, generated property accessors, JVM signatures, nullability annotations, checked exceptions, generic variance and existing overloads. Check file facade names before moving public top-level declarations. Kotlin default arguments alone do not provide ordinary Java overloads. Use JVM annotations only where an actual boundary needs them.

Treat platform values according to the Java contract. Establish nullability at the boundary when needed. Do not assume non-null merely because Kotlin accepts a dereference. Preserve resolution and evaluation when adopting synthetic properties or callable references. Apply the [Java guides](../java/design-patterns.md) to Java code in mixed changes.

---

# Structured Concurrency

Keep related work in a structured scope. Prefer suspending operations that complete with their work. Use `coroutineScope` for dependent children and supervision only when independent failures are intentional and handled. Await required results and propagate failures to the responsible caller.

Longer-lived work needs an explicit owner whose lifetime matches the work. Use its scope, account for child jobs and cancel them at shutdown. Do not detach work through unowned global scopes or replacement jobs. Respect dispatcher and platform thread requirements. Suspension alone does not make blocking work safe.

Preserve cancellation through broad exception handlers. Rethrow cancellation when caught, release resources on all paths and account for state changes across suspension. Do not move work across a suspension, dispatcher, lock, transaction or lifecycle boundary merely to simplify a chain.

# Scripts And Gradle

Keep script declarations with the configuration they own. Respect imposed DSL identifiers, generated accessors, implicit receivers, plugins and DSL markers. Never rename or wrap generated names for parity. Apply the [script spacing rules](code-style.md#scripts-and-dsls) inside every configuration block.

Preserve script evaluation order, Gradle configuration and execution phases, lazy registration, provider evaluation and task dependencies. Do not force a provider read or realise a task to shorten an expression. Keep meaningful dependency and configuration groups intact.

# Review Checklist

Complete the [general review](../design-patterns.md#review-checklist) and [Kotlin enforcement](code-style.md#enforcement) for the changed scope. The rules must already have been applied while writing; this is only a safety check. Confirm the owner, lifecycle, naming family, value semantics, API compatibility, receiver resolution and evaluation boundaries of each affected declaration. Pay particular attention to compiler-generated behaviour and script or coroutine lifetimes. Authors and reviewers must resolve contextual decisions before completion. A mechanical formatting pass cannot establish them.
