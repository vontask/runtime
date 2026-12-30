---
must-read: true
---

# Code Style

Follow the [Editorial Standard](editorial-standard.md) for all human-readable text, including internal prose.

This guide defines mandatory style for every language. Also read the applicable extensions for [Go](go/code-style.md), [Java](java/code-style.md), [Kotlin](kotlin/code-style.md), [Python](python/code-style.md), [TypeScript](typescript/code-style.md). Only explicit language overrides displace general rules.

Apply these rules while writing and verify every changed declaration and section before finishing. Required and forbidden layouts are binding. Personal preference or a more idiomatic alternative cannot override a requirement. Resolve conflicts through the stated precedence and applicable language rules. Never invent an exception.

Enforce forward: new, generated and intentionally modified code must comply. Follow surrounding conventions without copying isolated violations, and leave unrelated legacy code untouched unless normalisation is in scope.

Priority: naming lengths ([sector parity](#function-and-method-sectors) and [binding parity](#binding-parity)) come first, then package structure and type naming in the design-pattern guides, then mechanical layout. Renaming across call sites is expensive, so decide names while writing each declaration, never in later cleanup or review. Both parity rules are release-blocking: do not debate, excuse, waive or pad; a changed name that breaks its parity fails the task.

# Function And Method Sectors

A sector is a coherent local family of operations whose names share one odd or even word count. A type, module or local scope may contain several sectors. Methods have **no three-word ceiling**. Keep simple lifecycle verbs such as `load` and `save` where appropriate and preserve meaningful context for substantial operations.

Count each changed method's words against its actual neighbours and choose parity in this order.

1. Follow the established family or sector the operation belongs to.
2. Otherwise use the nearest preceding applicable method in source order. It wins between unlike neighbours.
3. With no preceding method, use the nearest following applicable method.
4. Without local context, use surrounding types, then module conventions.
5. For a new owner without such evidence, choose deliberately from its responsibilities.

Preserve imposed names. Explicit overrides and flexibly named callbacks supply local context even when adjacent imposed names differ. For annotated lifecycle and listener methods follow documented repository naming, otherwise the established codebase convention. Skip constructors, generated methods absent from source and strictly prescribed institutional hooks without such a convention. Apply the language extension's sector and accessor rules. Exact sibling counts belong to [design patterns](design-patterns.md#type-and-module-naming).

# Binding Parity

Locals, fields, **constants**, parameters, record components, pattern bindings and every other variable binding have a **hard three-word maximum**. Within each logical group use odd parity (one or three words) or even parity (two words). Four words exceed the limit even in an even group. Prefer the shortest precise name. The maximum never applies to methods or types. Checking naming lengths means checking both bindings and [sectors](#function-and-method-sectors).

```java
final Player player = event.getPlayer();
final UUID uuid = player.getUniqueId();
final Location lastKnownLocation = profile.getLocation();

final String oldLabel = arena.getLabel();
final String newLabel = input.label();
```

The first group counts 1, 1, 3; a two-word middle name would break it. The second counts 2, 2. Adjacent fields and constants follow the same discipline regardless of visibility or layout.

Choose groups from the relationship between declarations before deciding the layout.

* Identify genuine logical groups in declaration order. An independent group requires at least two related declarations. Different coherent groups may have different parity.
* Where an independent group exists, a lone declaration inherits from the preceding applicable group or declaration; leading singletons inherit from the first following group. A lone declaration between an odd pair and an even pair must therefore be odd.
* Where none exists, choose one parity for the entire sequence: the one giving the most concise, precise and natural names across all declarations. The first declaration has no special weight.
* Prefer odd parity when single words generally suffice, and even parity when two words better convey the context. Never add redundant words or manufacture groups to achieve parity.
* Parameters, locals and fields are separate domains. Each method or constructor parameter list has one parity across all lines. Mandatory gaps for annotations, modifiers, multiline layout or mutability never create groups by themselves.

# Naming-Length Exemptions

Test types, test functions and methods, and bindings inside tests are exempt from naming-length rules. Production code retains every rule.

# Identifier Vocabulary

Use concise, meaningful names and preserve established terms. Established repository vocabulary takes priority over generic library conventions; do not rename a family to accommodate one awkward addition.

Use equivalent verbs for equivalent operations, such as `getByName`, `getByUuid` and `getByRole`. Distinguish `get`, `find`, `resolve`, `lookup`, `fetch` and `load` only for real differences. Use `server`, `node` and `backend` consistently across types, fields and accessors.

Give every variable and parameter, including lambda parameters, a meaningful name, with `event` and `exception` in place of single-letter abbreviations. Prefer boolean adjectives such as `active` and `valid` to redundant `is` prefixes. When parity requires another word, add meaningful context.

Count camel-case and PascalCase components and underscore-separated words in either case consistently. An acronym counts once; prefer `Uuid`, `Http`, `Json` and `Sql` in authored camel case. Standalone numeric components count separately (`getVersion2` has three words). Established technical units such as `IPv4` count as one word. Keep imposed API spellings.

# Australian English

Use Australian English for new and intentionally changed identifiers, comments, log messages, documentation and other source text: `behaviour`, `colour`, `finalise`, `normalise`. Do not rename unrelated existing declarations to normalise spelling.

Keep conventional technical vocabulary in American English, including `artifact`, `serialize`, `deserialize`, `serializer`, `deserializer` and `serializable`. Preserve spellings imposed by a language, dependency, protocol, overridden API or established repository API family; do not create wrappers or rename external concepts solely to change spelling.

# Layout And Whitespace

Keep each line within **120 characters including indentation**. Keep expressions, declarations, signatures and calls on one line when they fit unless a structural rule, attached comment or intentional data layout requires more. Write one independent statement per line.

Indent by four spaces per level and four more for ordinary continuations. Do not use tabs for indentation or align columns automatically. Where the language uses braces, open on the header line unless a declaration rule specifies otherwise. Use conventional binary operator spacing, a space after commas and no padding just inside parentheses. Respect language syntax and significant whitespace.

Use LF according to repository configuration, no trailing whitespace and exactly one terminating newline. Preserve significant literal content, deliberate tables, formatter directives (including IntelliJ formatter-off/on regions) and applicable inspection suppressions.

# Statement Spacing

First remove redundant qualifiers where the language guide requires it and the change is safe. Then resolve each boundary **once** on the resulting source, in this order.

1. Protect source regions and significant literal content.
2. Apply structural rules, including block edges, joined branches and construct-specific lists.
3. Attach comments and annotations to their owners.
4. Classify neighbouring statements, resolve conditional boundaries by leading symbol and apply mandatory separation.
5. Preserve meaningful optional grouping; otherwise keep optional gaps compact.
6. Normalise remaining whitespace.

**Required** means exactly one blank line. **Optional** means zero or one: none by default, one only for meaningful grouping. **Forbidden** means zero. Reasons to separate never accumulate. Classify actual siblings in the same statement list as immutable declaration, mutable declaration, assignment, ordinary, compound, multiline or transfer.

| Neighbours | Separation |
|---|---|
| Different categories | Required |
| Immutable / immutable, mutable / mutable | Optional |
| Assignment / assignment, ordinary / ordinary | Conditional on [leading symbols](#leading-symbols) |
| Compound / compound, multiline / multiline | Required |

A compound statement counts as one unit. **Multiline** covers every other statement spanning lines, including declarations, assignments, chains and calls, even when two are related. A multiline transfer also ends its path. After an unconditional transfer, use the enclosing construct's rules for what follows, such as the next switch label.

## Blocks And Branches

Blank lines immediately inside either brace are forbidden for every type and executable body. Collapse genuinely empty bodies to `{}` but retain comments inside otherwise empty bodies. Always brace conditional and loop bodies in braced languages, and keep non-empty methods and control bodies across lines even for one statement. See Kotlin's rules for [expression bodies](kotlin/code-style.md#functions-and-accessors) and [conditional expressions](kotlin/code-style.md#control-flow).

Compound statements are guards, conditionals, loops, switches, exception handling, resource management, synchronisation and lexical blocks. Associated branches stay connected with no blank lines: `} else if (`, `} else {`, `} catch (`, `} finally {` and `} while (` for a terminating loop condition.

## Comments And Annotations

Attach a preceding explanatory comment to the following statement or declaration. It ordinarily starts a new section even between compatible declarations. Put separation before the comment, never at an opening block edge. A trailing comment belongs to the preceding statement, so separate after it. Keep documentation, annotations and their declaration together, and section headings with their groups.

Preserve comments inside expressions, calls, collections and arrays. Do not compact, move or delete content in ways that disturb comment placement or meaning.

## Local Declarations

Use immutable bindings wherever available unless reassignment is intentional. The referenced object may still change. Use explicit local types where supported unless the type is disproportionately long and the initialiser makes the type and purpose clear. Apply the specific inference and reassignment rules for [Kotlin](kotlin/code-style.md#bindings-and-types), [Go](go/code-style.md#declarations-and-types), [TypeScript](typescript/code-style.md#types-and-inference) and [Python](python/code-style.md#annotations-and-assignment).

Declare one variable per declaration except where construct syntax calls for several together. Uninitialised locals are declarations too; separate them from subsequent conditional initialisation. A declaration with annotations on separate lines is multiline.

Group related single-line declarations of the same mutability by purpose near their use. Definition dependencies and functional requirements take priority over that ordering.

```java
final Player player = event.getPlayer();
final UUID uuid = player.getUniqueId();

int attempts = 0;

while (pending(uuid)) {
    attempts++;

    retry(player);
}

record(uuid, attempts);
```

## Leading Symbols

Two single-line assignments, or two single-line ordinary statements, **require** one blank line when their leading symbol categories differ, even between related operations. Within the same category separation is **optional**.

Categories are unqualified calls, locals, parameters where distinguishable, instance fields, static fields, types, explicit `this` or `super` receivers and other applicable expression categories. Resolve them independently of editor colours, spelling or chain length.

## Assignments

Classify assignments, compound assignments and standalone increments and decrements by the **target's leading symbol**, ignoring the right-hand expression and operator position. This covers locals, instance and static fields, constructor writes and array elements: `scores[index] += amount` resolves `scores`, and `player.score++` resolves `player`.

Explicit setter calls are ordinary statements; property assignment syntax is an assignment even when it invokes a setter. An embedded assignment, as in `while ((line = reader.readLine()) != null)`, has no independent boundary.

Here `wins`, `losses` and `streak` are instance fields and `total` is a local.

```java
wins++;
losses += amount;
streak--;

total = wins + losses;

player.setScore(total);
```

## Ordinary Statements

Resolve the leading symbol of the expression itself. Here `player`, `profile` and `session` are locals, and the next two calls start with types.

```java
prepare();
execute();

player.sendMessage(message);
profile.save();
session.close();

MessagesConfig.get().send(player);
Cooldowns.reset(player);

finish();
```

## Explicit Transfers

Separate `return`, `continue`, `break`, `throw` and `yield` from any preceding sibling, including labelled transfers and final returns. Never pad a transfer that starts its block. Treat assertions as ordinary statements and preserve their semantics.

```java
if (!valid) {
    logger.warn("Invalid profile");

    return;
}

publish();
```

# Guards And Control Flow

A guard unconditionally exits the relevant scope when taken, possibly after logging, messaging or cleanup. Prefer early returns, loop continues and guards ending in `break` or `throw` to unnecessary nesting, even around a single operation.

Remove redundant `else` after an unconditional exit. Make rejection, failure or fallback the guard and leave the principal path and return outside the final guard. Preserve the original condition direction when neither outcome is secondary.

```java
for (final Order order : orders) {
    if (order == null || !order.isPaid() || order.isCancelled()) {
        continue;
    }

    process(order);
}
```

Simplify negation where equivalent, for example `!online || !valid` for `!(online && valid)`. Allow simple ternaries, but avoid nesting them by expressing the outer decision as a guard or conditional.

Only simplify where equivalence is established. Preserve evaluation order and count, side effects, short-circuiting, scope, definite assignment, transfer targets, exceptions and cleanup. Respect constructor and lambda boundaries and keep deliberate lexical scopes.

# Expressions And Calls

When a binary expression wraps, **begin the continuation with the operator**. Only the conditions of `if`, `else if` and traditional `for`, including their grouped operands, put binary operators at the end of the preceding line. Keep the first condition on the opening line, indent subsequent conditions one level and place the closing parenthesis on its own line aligned with the control keyword. Nested argument expressions, lambda bodies, and a traditional loop's initialiser and update do not inherit this exception.

Always lead wrapped ternary continuations with `?` and `:`, including in those three conditions. Keep unary operators attached to their operands; casts, increments and decrements do not follow binary wrapping. Prefer breaking within an initialiser. When breaking immediately after an assignment separator, keep it on the prefix line and indent the value.

Parenthesise mixed `&&` and `||` at the same level, as in `active && (owner || invited)`. Give a genuinely multiline nested group its own indentation and closing-parenthesis line. Extract cumbersome conditions into meaningful bindings when safe.

Keep calls and chains compact when they fit. An expanded ordinary argument list has one argument per continuation line, no internal blank lines and a dedicated closing-parenthesis line aligned with the owning invocation, including nested and chained calls, with indentation increasing for each nesting. A multiline chain may start with a compact accessor path. From the first wrapped link, put each subsequent link on its own continuation line at the same depth.

Preserve deliberate rows, internal grouping and comments in collection factories and suitable varargs data layouts, even when they could fit on one line. Ordinary arguments need a genuine data relationship to use this exception.

```java
final List<Integer> slots = List.of(
    0, 1, 2,
    9, 10, 11,
    18, 19, 20
);
```

# Accessor Usage

Extract genuinely repeated reads of the same accessor, property or getter in a function or method, including generated and fluent accessors, into an appropriately scoped local. Keep static singleton access such as `ExampleManager.get()` inline unless repeated excessively.

Preserve semantically distinct reads, including reads before and after mutation. Do not cache when changing evaluation count or timing could change the value, side effects or behaviour.

# Enforcement

Preserve intentional organisation. Do not manufacture groups with blank lines, add unnecessary declarations, extractions, wrappers or artificial delegates, pad names, reorder unrelated members, split short calls, flatten meaningful sections or change architecture to force compliance.

Developers and agents own semantic grouping, naming, architecture and extraction. Limit automatic fixes to mechanically safe changes that preserve comments and literals, and ensure combined fixes converge so repeating them leaves the result unchanged.
