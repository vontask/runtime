# Code Style

This mandatory extension applies when writing, changing, refactoring or reviewing Kotlin in `.kt` and `.kts` files, including Gradle Kotlin DSL scripts. Read [general code style](../code-style.md) and this guide together. Every general rule applies except for the explicit Kotlin differences below. Naming lengths (function-sector parity and binding parity) remain the highest-priority rules and apply while writing every declaration; package structure and class naming conventions come next. Use [Kotlin design patterns](design-patterns.md) with [general design patterns](../design-patterns.md) for feature choices and architecture.

Enforce forward while writing. New, generated and intentionally changed code must comply, and neither idiom nor formatter defaults excuse a violation. Leave unrelated legacy code alone unless normalisation is in scope.

---

# Annotated Contents

- [Function Sectors](#function-sectors) - **Mandatory:** Which functions participate in sector parity.
- [Binding Names](#binding-names) - **Mandatory:** Binding parity for Kotlin properties, constants and destructuring.
- [Kotlin Layout](#kotlin-layout) - **Mandatory:** Imports, modifiers, annotations and empty bodies.
- [Bindings And Types](#bindings-and-types) - **Mandatory:** Type inference, `val` and destructuring.
- [Functions And Accessors](#functions-and-accessors) - **Mandatory:** Return types, expression bodies and custom accessors.
- [Types And Members](#types-and-members) - **Mandatory:** Member spacing, property grouping and enums.
- [Declaration Headers](#declaration-headers) - **Mandatory:** Header, generic, inheritance and `where` wrapping.
- [Lists And Calls](#lists-and-calls) - **Mandatory:** Trailing commas, named arguments, lambdas and callable references.
- [Expressions And Operators](#expressions-and-operators) - **Mandatory:** Operator placement, Elvis, ranges and literals.
- [Statement Spacing And Receivers](#statement-spacing-and-receivers) - **Mandatory:** Redundant `this.` removal and leading-symbol resolution.
- [Control Flow](#control-flow) - **Contextual:** Braced bodies, `when` branch spacing and implicit results.
- [Scripts And DSLs](#scripts-and-dsls) - **Mandatory:** Multiline DSL calls as multiline statements.
- [Enforcement](#enforcement) - **Mandatory:** Mechanical-fix scope and equivalence requirements.

---

# Function Sectors

Apply [sector precedence](../code-style.md#function-and-method-sectors) within the owning type, file or local scope while writing or renaming every function, never in a final review. Follow an established family first. Otherwise the preceding applicable function wins over a following one. Keep the general fallback order when neither exists.

| Source declaration | Naming context |
|---|---|
| Ordinary, top-level, local, extension, overload, helper or flexible callback function | Participates. An annotation alone grants no exception. |
| Explicit override or contract-bound function | Keep its spelling and count it even beside a conflicting imposed name. |
| Explicit operator such as `get`, `set`, `invoke`, `plus` or `component1` | Keep the required name and count it like an override. The numeric component in `component1` counts separately. |
| Handwritten accessor function such as `getProfile()` | Preserve the API and count the function. Property accessor syntax introduces no independently named function. |
| Function annotated with a lifecycle hook annotation such as `@Register` or `@Unregister`, or a listener annotation such as `@Subscribe` or `@EventHandler` | Follow the naming conventions documented in the repository docs; when none are documented, follow existing conventions in that codebase. Do not impose generic sector parity over a documented or established convention. |
| Test code, including test functions | Exempt from naming-length rules. |
| Constructor, generated function absent from source or strictly prescribed institutional lifecycle hook | Skip in both directions. |

Do not count an implicit data class `copy` or generated component function. Do not create forwarding functions to change a sector.

---

# Binding Names

Apply [binding parity](../code-style.md#binding-parity) in full while declaring names. Count properties, constants, locals, parameters, loop and catch bindings and named lambda or destructured bindings. Keep each name at most three words. Each parameter list has one parity. Local, parameter and property domains are separate. Required spacing and separate lines never create independent groups. Test bindings are exempt from naming-length rules, as are test functions from [function-sector parity](#function-sectors).

* Count a primary constructor property in both the parameter list and the type's property sequence. Satisfy both wherever possible. Parameter parity wins a genuine conflict. Never add backing state or reorder declarations to change context.
* Use upper snake case for `const val`. Use lower camel case for ordinary `val` and `var`, even fixed references at file level, in objects or in companions. Both forms participate. A genuine backing property may prefix the exposed name with `_`, which adds no word.
* The language's accessor `field` and conventional setter parameter `value` are exempt. Other named bindings follow the normal rules. Keep conventional generic parameters such as `T` or `R` where clear.

```kotlin
private const val MAX_RETRIES = 3
private val retryDelays = listOf(100L, 500L, 1000L)
```

Both property names have two words. The list reference remains an ordinary property.

---

# Kotlin Layout

Apply [general layout](../code-style.md#layout-and-whitespace) throughout, including the 120-character limit.

* Separate package, imports and declarations by one blank line where present. Alphabetise one import group including functions and properties unless repository tooling imposes another grouping. Never use wildcard imports.
* Use conventional Kotlin modifier order. Omit redundant modifiers including `public` unless explicit API mode or another actual contract requires them. Keep each declaration annotation on its own line, parameter and type-use annotations inline and KDoc, annotations and declaration attached.
* Write `name: Type`, `class Profile : Serializable` and `fun <T : Any> identity(value: T): T = value`. Use one independent statement per line. Omit unnecessary semicolons.
* Omit unnecessary empty class bodies wherever permitted. Use `{}` for required empty bodies, including functions, constructors, accessors, control bodies and lambdas. Retain comments across lines. Never pad block edges or accumulate blank lines.

---

# Bindings And Types

Kotlin overrides the general explicit local type default. **Prefer inference for locals and private properties**, including ordinary primitive and literal initialisers. Specify the type whenever it establishes intended nullability, numeric width, an abstraction boundary, a contract or another meaningful distinction. Give every externally exposed property an explicit type, including computed and delegated properties.

Use `val` unless reassignment is intentional. Reserve `var` for that case. A stable reference may point to a mutable object. A read-only property may compute a different value on each access. Function parameters and loop bindings are inherently immutable.

```kotlin
private fun countVisits(names: List<String>): Map<String, Int> {
    val counts = mutableMapOf<String, Int>()

    for (name in names) {
        counts[name] = counts.getOrDefault(name, 0) + 1
    }

    return counts
}
```

Use meaningful destructuring for map entries, pairs and domain components whose order is clear. One destructuring declaration occupies one statement boundary. Count every named component in its binding domain. Use `_` for deliberately unused destructuring or lambda bindings and exclude it from parity. Do not discard a component mechanically when skipping its evaluation would change behaviour.

---

# Functions And Accessors

Give every value-returning function an explicit return type, including private, local, extension and expression-bodied functions. Omit redundant `Unit` annotations. Preserve a required annotation when omission would change inference or violate a contract. Prefer a single-line expression body for a simple fitting expression. Use a block for procedural logic or an expression that needs wrapping. Return values explicitly from block-bodied functions.

Place each custom getter and setter on its own continuation line. Keep a fitting simple accessor expression there. Use a block for wrapped expressions and procedural work, with normal statement spacing. A restricted setter also takes a continuation line.

```kotlin
class SessionState {
    var session: String? = null
        private set

    val active: Boolean
        get() = session != null

    fun connect(name: String) {
        session = name
    }

    fun matches(name: String): Boolean = session == name
}
```

---

# Types And Members

Apply member spacing to classes, interfaces, objects, companions, anonymous objects, nested types and enum entry bodies. Preserve meaningful order. There is no universal member sequence.

Separate members and sections by exactly one blank line, including every pair of functions, short expression bodies, overloads, bodyless declarations, secondary constructors, nested types and independent `init` blocks. Apply executable spacing inside initialisers. Secondary constructor delegation such as `: this(name)` belongs to the header and creates no statement boundary.

Group compatible single-line properties by purpose and mutability at both member and file level. Separate `val` and `var` sections. Isolate annotated and multiline properties on both sides, including custom accessors, restricted setters and multiline delegates. Keep each accessor attached to its property.

## Enums

Begin each entry on a separate line. Keep entries adjacent even with multiline arguments or bodies. End the last entry with a trailing comma. When members follow, include the required semicolon after that comma and separate the member section by one blank line. Omit the semicolon when there are no following members.

```kotlin
enum class AccessMode {
    PRIVATE,
    PUBLIC,
    ;

    fun allows(owner: Boolean): Boolean = this == PUBLIC || owner
}
```

---

# Declaration Headers

Keep fitting primary and secondary constructor headers, function signatures, supertypes and constraints compact. Apply [list layout](#lists-and-calls) to expanded parameters including constructor properties. Attach an immediately following body brace to the closing delimiter unless a wrapped clause intervenes.

Keep a simple generic bound inline. Expand long type parameter lists one per continuation line and close on a dedicated `>` line, continuing the declaration there as syntax requires. Apply the same parameter layout to function types, including a dedicated closing parenthesis followed by `-> Result`.

## Inheritance And Constraints

When a complete header needs wrapping, move a fitting inheritance list to one continuation line beginning with `:`. Treat a fitting `where` clause the same way. Start each subsequent wrapped clause on its own continuation line. Place a single opening body brace on a separate line aligned with the declaration after the last wrapped clause. Do not add an otherwise unnecessary body.

```kotlin
class PersistentProfileRepository(private val storage: AutoCloseable, profiles: Map<String, String>)
    : AutoCloseable, Map<String, String> by profiles
{
    override fun close() {
        storage.close()
    }
}
```

If the clause itself cannot fit, retain `:` or `where` on the header when it fits there. Put each supertype or constraint on a separate continuation line. If the marker cannot fit or starts a subsequent expanded clause, give it a continuation line of its own and indent the entries one further level. Separate entries with commas. Kotlin's ordinary supertype and `where` lists have no terminal comma in the [published grammar](https://kotlinlang.org/spec/syntax-and-grammar.html). Apply the trailing comma rule wherever the target syntax supports it.

---

# Lists And Calls

**Require a trailing comma in every supported multiline list. Omit it in a single-line list.** Judge the list itself. An attached multiline trailing lambda does not make a compact parenthesised list multiline. Respect the configured Kotlin language version, including the script compiler.

Apply this to value arguments, parameters, type arguments and parameters, function types, destructuring, enum entries, lambda parameters and other supported lists. Expand ordinary lists one item per continuation line without blank lines and put the closing delimiter on its own line aligned with the owning construct, including nested and chained invocations. Preserve real collection and vararg rows, grouping and comments, including the final comma.

```kotlin
private val slots = listOf(
    0, 1, 2,
    9, 10, 11,
    18, 19, 20,
)
```

Name selected arguments when that clarifies boolean flags or ambiguous values. Keep clear positional arguments where legal. Preserve overload selection, argument evaluation order and externally imposed parameter names.

## Lambdas And References

Name every used lambda parameter explicitly and meaningfully. Infer its type where clear. Do not use implicit `it`. A receiver needs no artificial parameter. Keep fitting single-expression lambdas compact, as in `names.filter { name -> name.isNotBlank() && name != excluded }`. Use spaces inside nonempty inline braces and `{}` for an empty lambda.

Prefer trailing lambda syntax when appropriate. Remove empty argument parentheses for a sole trailing lambda when equivalent. A multiline trailing lambda alone never forces preceding arguments to expand. If ordinary arguments need expansion, attach the lambda to the closing parenthesis. Apply executable spacing inside the lambda.

```kotlin
fun renderReport(records: List<String>): String {
    return records.joinToString(
        separator = " | ",
        prefix = "Accepted registration requests in submission order: ",
        postfix = ".",
    ) { record -> record.trim().uppercase() }
}
```

Prefer a clearer equivalent callable reference over a trivial forwarding lambda. Preserve receiver evaluation, overload resolution and observable behaviour.

---

# Expressions And Operators

Apply [general expression wrapping](../code-style.md#expressions-and-calls). Lead wrapped binary operators by default. Trail them in `if` and `else if` conditions, including grouped operands. Keep the first condition on the opening line, indent subsequent conditions one level and align a wrapped control header's closing `) {` with the control keyword. Kotlin has no three-part `for` condition. Nested arguments and lambda bodies start fresh contexts.

Respect [Kotlin newline parsing](https://kotlinlang.org/spec/syntax-and-grammar.html). For example, `&&` and `||` can lead continuations. A fresh line starting with `+` or `-` after a complete expression can become a separate unary expression. Trail the operator when leading it would alter parsing or require otherwise unnecessary parentheses. Never add parentheses merely to force operator placement. **Always lead a wrapped Elvis continuation with `?:`**, including in conditions.

Keep assignment separators on the prefix. Parenthesise mixed `&&` and `||`, indent nested multiline groups and close each on its own line. Keep unary operators attached. After a compact initial path use one link per continuation line beginning with `.` or `?.`. Preserve the precise safe-call boundaries.

Write `0..<size` and `0..size` without padding. Space named infix operations as in `size downTo 1 step 2` and `name to profile`.

## Literals

Prefer templates over unnecessary concatenation. Write `"$name"` for a simple name and `"${profile.name}"` for a qualified expression. Keep braces when adjacent text would extend the identifier. Preserve raw-string content including indentation, margins and line endings. Establish equivalent output before reindenting even with `trimIndent` or `trimMargin`.

Use uppercase `L`. Group ordinary decimal literals of five or more digits meaningfully with underscores, as in `50_000L`. Preserve established forms for years, identifiers and protocol values.

---

# Statement Spacing And Receivers

Apply the [spacing matrix and precedence](../code-style.md#statement-spacing), including its resolution order, unchanged to actual sibling statements.

First remove redundant `this.` on reads, writes and calls, including in constructors and receiver lambdas. Retain qualification whenever necessary to preserve resolution or behaviour. Account for shadowing, implicit receiver priority, dispatch and extension receivers, labelled `this` and DSL markers. Never rename a binding to remove qualification.

Resolve the resulting leading symbols afresh. Distinguish locals, parameters, member properties, top-level properties, object or companion members, type receivers, explicit receivers and unqualified calls including implicit receiver calls. Resolve the actual receiver in nested scopes. Neither spelling, editor colour nor chain length decides the category.

* Classify standalone `=`, compound assignments and standalone increments or decrements by the target's leading symbol. For `counts[name] += amount` resolve `counts`, ignoring index and right side. A property write is an assignment even when delegated. An explicit setter call is ordinary.
* Classify ordinary expressions by their own leading symbol. Within either single-line category a change of leading category requires one blank line. Always separate assignments from ordinary statements. Isolate every multiline statement and compound independently.

```kotlin
class ScoreBoard {
    private var wins = 0
    private var losses = 0

    fun reset(wins: Int) {
        this.wins = wins

        losses = 0
    }
}
```

The parameter shadows the first property. The explicit receiver and unqualified property require separate assignment sections.

---

# Control Flow

Brace ordinary control bodies across lines, even single-statement guards. A simple value-producing `if` may use unbraced branches, as in `val limit = if (active) maximum else minimum`. Use braced multiline expressions when branches genuinely produce values. Avoid nested conditional expressions.

Apply [guard simplification](../code-style.md#guards-and-control-flow) and [null safety](design-patterns.md#null-safety). Preserve smart casts, scope, cleanup, inline boundaries and non-local or labelled transfers. Attach labels directly as in `outer@ for (group in groups)` and `continue@outer`. Prefer ordinary loops for procedural iteration over convoluted `forEach` and labelled returns.

## Branches And Results

Spacing between `when` branches is optional and defaults to compact: keep adjacent branches together, even when their expressions span multiple lines, and preserve an intentional single blank line only for meaningful grouping regardless of whether a branch is block-bodied. Statement spacing does not override `when` branch spacing. Apply normal spacing inside branch blocks. Classify the enclosing statement separately, including a multiline declaration initialised by `when`.

Separate a final implicit non-`Unit` result in a value-producing block from preceding siblings just like an explicit return. This includes branches, lambdas and value-producing `try` or `catch` blocks. No gap precedes a sole result. A final ordinary `Unit` operation gains no special boundary.

```kotlin
fun describeScore(score: Int, record: (Int) -> Unit): String {
    return when (score) {
        0 -> "No points"
        1 -> "One point"
        else -> {
            record(score)

            "$score points"
        }
    }
}
```

---

# Scripts And DSLs

Treat each multiline DSL call as a multiline statement. Isolate it on both sides where siblings exist. Compatible single-line calls may stay grouped. Inside every block apply the same assignment categories, nested block separation and comment attachment. Preserve meaningful dependency and configuration groups. Follow [script ownership](design-patterns.md#scripts-and-gradle) for generated names, receivers and evaluation order.

---

# Enforcement

Formatting requirements are binding even where automatic repair is unsafe. Check syntax, list boundaries, layout and spacing deterministically once the relevant structure and symbols are known. Authors and reviewers must decide meaning, parity groups, sectors, extraction and architecture in context. Never manufacture declarations, groups, padding, wrappers or delegates. No automatic rename or semantic extraction is required.

Every automatic change must preserve parsing, flow-sensitive types, smart casts, nullability, Java platform types, implicit and extension receivers, DSL resolution, overloads including operators, delegation, getter evaluation, order and side effects, coroutine boundaries, inline semantics, non-local returns and labels. If equivalence is uncertain, leave the transformation to review. Remove proven redundant qualification before spacing, re-resolve symbols and ensure repeated fixes produce no further changes.
