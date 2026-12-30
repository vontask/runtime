# Code Style

This guide defines the mandatory Java-specific code style for participating repositories. Use it whenever writing, modifying, refactoring, or reviewing Java code.

This is an extension, not a replacement. A Java task must read the general `code-style.md` guide and this guide. Every requirement here is additional. Where this guide is stricter than the general guide, this guide wins. Where this guide is silent, the general guide still applies. Naming lengths remain the highest-priority style rules, followed by package structure and class naming in the design-pattern guides; apply them while writing every declaration.

Every rule in this guide is a hard constraint. Do not weaken, reinterpret, or ignore a rule because another form seems more idiomatic, conventional, concise, pragmatic, or readable.

Enforce forward as code is written. Touching a file or class does not make unrelated pre-existing violations part of the task. Do not copy those violations into new code, but do not rename or reformat unrelated legacy declarations unless the requested work changes them or explicitly includes normalisation.

---

# Annotated Contents

- [Method Sectors](#method-sectors) - **Mandatory:** Sector participation table, event-handler names and accessor style.
- [Bindings And Finality](#bindings-and-finality) - **Mandatory:** Explicit `final`, explicit local types and binding naming.
- [Java Layout](#java-layout) - **Mandatory:** Imports, spacing forms, annotations and the method-call/reassignment spacing exception.
- [Member Qualification](#member-qualification) - **Mandatory:** Omit redundant `this.` except where resolution requires it.
- [Expressions And Operators](#expressions-and-operators) - **Mandatory:** Operator placement in wrapped expressions, control headers, calls and lambdas.
- [Control Flow](#control-flow) - **Mandatory:** Guards, labels, switches, try and synchronised.
- [Types And Members](#types-and-members) - **Mandatory:** Member spacing, field sections, constants, enums and records.
- [Declaration Headers](#declaration-headers) - **Mandatory:** Wrapping of parameters, `throws`, type clauses and generics.
- [Arrays And Literals](#arrays-and-literals) - **Mandatory:** Array padding, trailing commas, text blocks and numeric literals.
- [Enforcement](#enforcement) - **Mandatory:** Mechanical fix scope and ordering.

---

# Method Sectors

Use the [general sector precedence](../code-style.md#function-and-method-sectors) in Java source order. Apply method-sector parity while writing every method, never in a later review or cleanup; a violation fails the task. For example, `register`, `unregister` and `publishCurrentHeartbeat` form an odd sector followed by the even profile operations `findProfile` and `saveProfile`. A four-word operation such as `publishCurrentServerState` needs genuine domain context. Do not collapse rich behaviour into vague single verbs.

| Declaration | Effect on local parity |
|---|---|
| Explicit ordinary method, accessor, overload, static, private, default or helper method | Participates. Overloads share a name. |
| Explicit override | Preserve the inherited name and count it as local context, even beside an override of opposite parity. |
| Flexible framework callback | Participates. Respect any actual external naming constraint; annotations covered by the next row are governed by that convention instead. |
| Lifecycle hook or listener annotation such as `@Register`, `@Unregister`, `@Subscribe` or `@EventHandler` | Follow the naming conventions documented in the repository docs; when none are documented, follow existing conventions in that codebase. Do not impose generic sector parity over a documented or established convention. |
| Test code, including test methods | Exempt from naming-length rules. |
| Strict institutional lifecycle hook | Keep the prescribed name and skip it in both directions. It neither establishes nor interrupts a sector. |
| Constructor or generated method absent from source | Skip it. |

For example, between inherited `run()` and `onDisable()`, a new operation with no established family takes odd parity from `run()`. Below `onDisable()` it takes even parity. Above both, it looks forward to `run()`. An intervening prescribed component hook such as `onRegister`, `onUnregister`, `register$ClassName` or `unregister$ClassName` changes none of these decisions. A lifecycle-like spelling alone is insufficient. Never evade an override with wrappers, constructor-time setter calls or indirect delegates.

## Event Handlers

Follow the event-handler naming conventions documented in the repository docs. When none are documented, use `on` plus the exact simple event name with its trailing `Event` removed. For example, `ServerReadyEvent` gives `onServerReady` and `ProfilesLoadedEvent` gives `onProfilesLoaded`. Do not abbreviate or substitute a generic verb. Only multiple handlers of the same event type in one class take meaningful purpose suffixes, yielding `on<EventName><Purpose>`. Count the resulting names when choosing neighbouring parity where the documented or existing convention does not govern them.

## Accessor Style

Use one intended style for explicit accessors per class. JavaBean accessors use forms like `getProfile()`, `setProfile(profile)` and `isEnabled()`. Fluent accessors use `profile()`, `profile(profile)` and `enabled()`. Determine style from the class, siblings, module and repository guidance in that order. Mixed legacy accessors do not justify further mixing or unrelated cleanup.

An established accessor contract takes precedence over sector parity. For a JavaBean property `lastLogin`, keep `getLastLogin()` and `setLastLogin(...)` even in an otherwise even sector. Never distort the field name, change the API, switch styles or add aliases to force a match. When the contract leaves a genuine naming choice, follow the sector. Explicit accessors still supply local parity context for neighbouring methods.

Generated methods absent from source are excluded from explicit accessor style. A generated `getProfile()` can coexist with an explicit fluent `arena()`. A handwritten trivial getter still participates. Follow the [Lombok rules](design-patterns.md#lombok) for boilerplate and the general [accessor extraction rule](../code-style.md#accessor-usage) for repeated reads.

---

# Bindings And Finality

Use explicit `final` wherever Java permits for bindings that are never reassigned, including uninitialised locals assigned once, method and constructor parameters, catch parameters, enhanced-for variables, resource declarations and supported `instanceof` and switch pattern bindings. A final reference may refer to a mutable object. Lambda parameters are exempt. Never introduce explicit lambda types solely to add `final`.

Use explicit local types. Reserve `var` for disproportionately long types such as a deeply parameterised `Map.Entry` whose initialiser makes the type and purpose clear. Declare one variable at a time except where syntax calls for multiple declarators, such as a traditional `for` initialiser.

Apply [binding parity](../code-style.md#binding-parity) while declaring names to fields, constants, locals, parameters, record components and other variable bindings, including patterns. Each name has at most three words. A parameter list has one parity independent of the locals. Here the parameters have two words each and the local has one. Test code is exempt from naming-length rules, including [method-sector parity](#method-sectors).

```java
public void rename(final SourceArena sourceArena, final String newLabel) {
    final String previous = sourceArena.getLabel();

    sourceArena.setLabel(newLabel);

    audit(previous, newLabel);
}
```

Conventional generic parameters such as `T`, `K`, `V`, `E` and `R` are valid. Use descriptive type parameters for complex domain relationships.

---

# Java Layout

Apply the [general layout](../code-style.md#layout-and-whitespace) and [statement spacing matrix](../code-style.md#statement-spacing) throughout Java source.

* Separate the package, import groups and type declaration by one blank line. Separate ordinary and static imports, alphabetise within configured groups and avoid wildcards. Use [simple type names](design-patterns.md#type-imports).
* Write `if (ready)`, `send(player, message)`, `(Player) sender`, `Map<String, Profile>`, `int[] slots`, `Profile::save` and `profile -> profile.active()`. Keep array brackets on the type.
* Use conventional Java modifier order. Put each declaration annotation on its own line. Keep parameter and type-use annotations inline. Javadoc, annotations and declaration form one inseparable unit.
* No type or executable body has blank-line padding. Use `{}` for empty types, constructors, methods, overrides, catches and control bodies. Keep commented bodies open across lines.

## Statement Spacing Exception

As a Java-specific exception to the general required separation between assignments and ordinary statements, separation between an adjacent method-call statement and reassignment statement is optional when both leading symbols resolve to fields or local variables. It applies in either order, including different variables and mixed field and local categories. Both statements must either use explicit `this.` qualification or neither may use it. Parameter-led and class-led statements, unqualified method calls and mixed qualification retain the general required separation.

```java
task.cancel();
plan = null;

this.task.cancel();
this.plan = null;
```

```java
this.task.cancel();

plan = null;
```

Existing optional blank lines remain optional, and higher-priority spacing requirements such as comments, transfers, multiline statements and compound statements still apply.

---

# Member Qualification

Omit redundant `this.` on field reads, field writes and method calls throughout Java, including constructors. Write `refresh()` when it resolves to the same method on the same receiver. Retain qualification wherever omission would change symbol resolution or behaviour, including when a parameter shadows a field. Never rename a binding merely to remove qualification.

```java
public Profile(final UUID uuid) {
    this.uuid = uuid;

    active = true;
    attempts = 0;
}
```

The parameter shadows `uuid`, so the first target starts with explicit `this`. The remaining targets start with unqualified instance fields and may stay together. The [leading symbol rule](../code-style.md#leading-symbols) requires the gap between these categories.

---

# Expressions And Operators

Apply [expression wrapping](../code-style.md#expressions-and-calls) to the expression being continued. Binary operators lead in field and local initialisers, assignments, `return`, `throw`, `yield`, `assert`, `while` and `do-while` conditions, method and constructor arguments, expression lambdas and guarded switch patterns. This includes arithmetic and string concatenation.

```java
final boolean allowed = permissions.hasPermission(player, Permissions.REGION_MANAGEMENT)
    && regions.canModify(player, region);
```

Only `if`, `else if` and traditional `for` **conditions** trail binary operators. Keep the first condition on the opening line, indent subsequent conditions one level and keep the closing parenthesis of a wrapped control header on its own line with the opening brace.

```java
if (permissions.hasPermission(player, Permissions.REGION_MANAGEMENT) &&
    regions.canModifyProtectedRegion(player, region)
) {
    updateRegion(region);
}
```

For a wrapped traditional `for` header, keep the initialiser on the opening `for (` line and put the condition and update on separate continuation lines. Keep both semicolons on the clauses they terminate. Indent further lines of the condition one additional level. Only the condition trails binary operators. Align `) {` with `for`.

```java
for (int index = firstSlot;
    index < inventory.getSize() &&
        layout.isStorageSlot(index) &&
        permissions.canModifySlot(player, inventory, index);
    index++
) {
    clearSlot(inventory, index);
}
```

Parentheses alone preserve the enclosing operator rule. Here the nested alternatives are part of the `if` condition, so `||` trails just like `&&`. Indent the operands one level inside the group and align the group's closing parenthesis with its opening parenthesis.

```java
if (player.isOnline() &&
    (
        permissions.hasPermission(player, Permissions.REGION_MANAGEMENT) ||
        regions.hasTemporaryBuildAccess(player, region, instant)
    )
) {
    updateRegion(region);
}
```

A method argument within that condition uses leading operators inside the argument. A lambda starts its own expression or statement context, including explicit returns. Wrapped `?` and `:` always lead, even in the three exceptional conditions. Keep assignment separators on the prefix when breaking directly after them. Wrapped multi-catch `|` and intersection-bound `&` also lead.

```java
final String message = permissions.canManageRegion(player, region)
    ? messages.managementInstructions(region)
    : messages.accessDenied(region);

player.sendMessage(message);
```

## Calls And Lambdas

Follow the general argument rules for both methods and constructors, including a compact accessor path before a wrapped chain and closing parentheses aligned with their owning invocations.

```java
final String message = MessagesConfig.get().arena().label().labelUpdated()
    .replace("{old}", oldLabel)
    .replace("{new}", newLabel)
    .render();
```

Omit parentheses around one implicitly typed lambda parameter. Prefer an expression lambda for one simple expression. When it wraps after `->`, indent the expression beneath the arrow and close the call on a dedicated line at the call's indentation.

Use a block for multiple statements or when it clarifies structure. Apply normal statement spacing inside. A block lambda alone does not expand the surrounding argument list. Expand it one argument per line only if the list independently requires wrapping.

```java
execute(player, () -> {
    prepare();
    finish();
});
```

Prefer a clearer equivalent method reference to a forwarding lambda only after checking receiver evaluation timing, overload resolution and other observable behaviour.

---

# Control Flow

Apply [guard simplification](../code-style.md#guards-and-control-flow) to void methods, equivalent non-void paths, constructors, void-compatible block lambdas, loops and other legal targets. Check Java flow scoping of pattern variables, definite assignment, floating-point NaN comparisons, constructor rules, exception paths and `try`/`finally` effects. A lambda return exits the lambda. Preserve lexical blocks used to restrict scope.

Separate a standalone statement label from its statement by one blank line. Preserve exactly which statement a labelled `break` or `continue` targets.

```java
outer:

for (final Game game : games) {
    for (final Player player : game.players()) {
        if (excluded(player)) {
            continue outer;
        }

        process(player);
    }
}
```

## Switches

Keep either a statement or an expression as appropriate. Statement spacing does not override switch branch spacing. Formatting alone never requires conversion. Classify the enclosing statement separately. A local initialised by a multiline switch expression is a multiline declaration.

* Spacing between arrow rules is optional and defaults to compact: keep adjacent rules together, even when their expressions span multiple lines, and preserve an intentional single blank line only for meaningful grouping regardless of whether either rule is block-bodied. Apply executable spacing inside rule blocks.
* Spacing between populated colon-style groups is optional and defaults to compact: keep adjacent groups together or preserve an intentional single blank line only for meaningful grouping. Keep consecutive fall-through labels sharing a body adjacent, with no blank line before their body. Standalone statement-label spacing does not apply.
* Apply transfer spacing to `break` and `yield`. Guarded patterns use leading binary operators on continuations and follow the binding rules.

```java
final int points = switch (result) {
    case WIN -> 3;
    case DRAW -> 1;
    default -> {
        recordLoss();

        yield 0;
    }
};
```

## Exceptions And Synchronisation

Treat `try`, its resources, all catches and `finally` as one compound statement. Join the branches. Use a meaningful catch parameter, normally `exception` or `ignored` for a deliberately unused exception. Keep empty catches as `{}`.

Keep a resource header compact when it fits. Otherwise put each resource on its own continuation line with semicolon separators, then close with `) {` aligned with `try`. Do not apply local section spacing within the header. In a wrapped multi-catch, place each continued `|` before its type. Apply ordinary compound and block-edge rules to `synchronized`.

---

# Types And Members

Preserve meaningful declaration order and architectural relationships, including the [singleton field order](design-patterns.md#singleton-services). There is no universal member order. Never rearrange members to manipulate parity or layout.

Use exactly one blank line between distinct members or sections. This includes field sections, constructors, methods (even overloads, abstract methods and bodyless interface declarations), nested types, static initialisers and instance initialisers. Use executable spacing inside initialiser blocks. Anonymous classes and enum constant class bodies use type-body rules.

## Fields And Constants

Compatible single-line fields that share the same explicit visibility modifier form a field section. Separate static from instance fields, and separate fields that do not share the same explicit visibility modifier. Within each section, separate final from non-final fields only when at least one consecutive run contains two or more fields of the same finality; strictly alternating finality may remain unseparated. Isolate each annotated field and each multiline declaration or initialiser from neighbouring fields by one blank line. These gaps do not establish naming groups.

Use upper snake case for ordinary constants and static final fixed values, shared instances and persistent shared references, including mutable collection references. Count underscore-separated words for field parity. All three names below are even.

```java
private static final int MAX_PLAYERS = 100;
private static final String DEFAULT_LABEL = "Default";
private static final Duration SAVE_INTERVAL = Duration.ofSeconds(30);
```

Use different capitalisation only where the field name intentionally determines the generated accessor API, such as `get` for fluent `get()` or `profiles` for `profiles()`. An unrelated Lombok annotation grants no exception. The field still counts towards parity and the three-word maximum, even though the generated method is absent from source.

## Enums

Start each constant on its own line. Keep the list connected with **no blank lines between constants**, including multiline arguments and individual class bodies of different sizes. Never put a trailing comma after the last enum constant, including before a semicolon. Separate the list from following members by exactly one blank line.

```java
public enum AccessMode {
    RESTRICTED {
        @Override
        public boolean allows(final Player player) {
            return player.isOp();
        }
    },
    PUBLIC;

    public boolean allows(final Player player) {
        return true;
    }
}
```

## Records

Keep components inline when they fit. Otherwise put each component on its own continuation line and dedicate a line to the closing parenthesis with the opening brace. Use only legal component modifiers. Apply ordinary type spacing to the body and constructor spacing to compact constructors. An empty record uses `{}`.

---

# Declaration Headers

Keep signatures and type headers together when they fit, including any clauses. Expand a parameter list that needs to wrap with one parameter per continuation line and a dedicated closing-parenthesis line aligned with the declaration. Keep parameter annotations inline. Attach the opening brace to the closing delimiter when no clause intervenes.

```java
public void transfer(
    final PlayerSession session,
    final ServerDestination destination,
    final TransferOptions options,
    final TransferCallback callback
) {
    session.transfer(destination, options, callback);
}
```

Separate explicit `this(...)` and `super(...)` constructor invocations from neighbouring statements by one blank line. Preserve invocation and statement order.

## Throws And Type Relationships

When a declaration wraps and its `throws` clause fits on one continuation line, place the whole clause there. Place the body brace on a separate line aligned with the declaration.

```java
public void importProfiles(final ProfileRepository repository, final ProfileArchive archive)
    throws IOException, SQLException
{
    repository.store(archive.read());
}
```

If the clause itself cannot fit on a continuation line, keep the keyword on the header line where it fits and list one exception per continuation line.

```java
public void restore(final ProfileArchive archive) throws
    InvalidProfileFormatException,
    UnsupportedArchiveVersionException,
    ProfileStorageUnavailableException,
    IOException
{
    archive.restore();
}
```

Apply the same decision to `extends`, `implements` and `permits` in Java order. When several clauses wrap, start each subsequent clause on a fresh continuation line. Keep a fitting clause together. If a keyword cannot stay on the header or begins a subsequent expanded clause, give it its own continuation line and indent its types one further level. Use one separate opening brace after the final wrapped clause. Empty bodies still use `{}`.

```java
public abstract sealed class ProfileRepository
    extends PersistentRepository<PlayerProfile>
    implements ProfileLookup, AutoCloseable
    permits LocalProfileRepository, RemoteProfileRepository
{
    public abstract void flush();
}
```

## Generic Parameters

Keep a fitting generic parameter list compact. When expanded, place one parameter per continuation line and close on a dedicated `>` line. Attach an immediately following opening brace there (`> {`) unless a clause intervenes. Begin each continued intersection bound with `&`.

---

# Arrays And Literals

Pad single-line array initialisers inside both braces, as in `final int[] slots = { 0, 1, 2 };`. Pad nested rows too. Preserve meaningful rows and deliberate data alignment without forcing one element per line. Trailing commas are forbidden in array initialisers, including nested rows.

```java
final int[][] slots = {
    { 0, 1, 2 },
    { 9, 10, 11 },
    { 18, 19, 20 }
};
```

Treat a declaration containing a multiline text block as multiline. Protect significant whitespace inside the literal. Group ordinary decimal literals of five or more digits with underscores where clearer, for example `50_000L`. Preserve conventional forms for years, identifiers and protocol values. Use uppercase `L` for long suffixes.

---

# Enforcement

The guides remain authoritative beyond the mechanically safe subset enforced by tooling. Java Style fixes may apply layout, safe finality and provably equivalent control-flow simplifications. Leave repeated getter extraction and other semantic decisions to developers and agents.

Automatically remove redundant `this.` only when unchanged resolution and behaviour are proven. Run removal **before spacing enforcement**. Resolve leading symbols again on the resulting assignment targets and ordinary statements. A scoped Fix All must apply enabled fixes in this order so a second pass leaves the source unchanged.
