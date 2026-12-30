# Code Style

Apply [general code style](../code-style.md) and the [general](../design-patterns.md) and [Python](design-patterns.md) design rules when designing, writing, refactoring or reviewing Python. Only explicit Python differences below override general rules. Enforce binding lengths and function sectors first, exact type and module families and placement next, then layout. Apply every rule as you write new, generated or intentionally changed code. Leave unrelated legacy code alone. Idiom, convenience, readability and tool defaults never excuse violations.

# Annotated Contents

- [Function Sectors](#function-sectors) - **Mandatory:** Separate prescribed methods from ordinary callbacks and decorators.
- [Binding Names](#binding-names) - **Mandatory:** Count every authored target including unpacking, captures and keyword parameters.
- [Annotations And Assignment](#annotations-and-assignment) - **Mandatory:** Type interfaces and distinguish first bindings from subsequent writes.
- [Imports And Layout](#imports-and-layout) - **Mandatory:** Respect significant indentation, attached decorators and expression continuation.
- [Guards And Iteration](#guards-and-iteration) - **Mandatory:** Preserve transfer targets, lazy consumption and repeated observations.
- [Review Checklist](#review-checklist) - **Mandatory:** Check semantic groupings beyond formatter and type checker coverage.

# Function Sectors

Apply [sector precedence](../code-style.md#function-and-method-sectors) to `def` and `async def` in the owning module, class or enclosing function. Follow the established family first, then the nearest preceding applicable declaration, then the following one, then surrounding owners. Include nested functions, factories, generators, static and class methods, decorators and flexibly named callbacks. A decorator or leading underscore grants no exemption. Count overloads as one operation. Functions have no three-word limit.

* Preserve prescribed data-model methods such as `__init__`, `__iter__` and `__aexit__`. Skip these fixed dunder hooks and strictly prescribed lifecycle hooks in both directions. Ordinary explicit overrides and protocol methods keep their spelling and supply context. A user-invented dunder is never a naming solution.
* In a class with `load`, `__iter__` and `save_record`, a new unrelated operation between the hook and `save_record` takes odd parity from `load`. Below `save_record` it takes even. An established family wins over either neighbour.
* Count a property getter and its attached setter or deleter once under the shared attribute name. Keep the access contract. A private backing attribute is a binding. An explicit `get_record` function participates normally.
* Anonymous lambdas supply no function name. Count their parameters. A callback stored in a variable retains binding rules. Use a named function for a reusable operation or any logic needing statements.

# Binding Names

Use `snake_case` for functions, variables, fields, parameters, packages and modules, `PascalCase` for named types and `UPPER_SNAKE_CASE` for constants. Count underscore-separated vocabulary, embedded camel-case components, acronyms and standalone numbers under [identifier vocabulary](../code-style.md#identifier-vocabulary). Ignore privacy underscores, a keyword-avoidance suffix and unpacking stars. `_user_id` counts two, `MAX_RETRY_COUNT` three and `version_2` two. Preserve Australian spelling. Never fuse words or abbreviate away meaning.

Apply [binding parity](../code-style.md#binding-parity) with the hard three-word maximum. Fields including dataclass attributes, module values, parameters and locals are separate domains. Instance attributes created through `self` are fields even when first assigned in a method. Count them in their actual field family. A later write creates no new name.

* Use `self` for instance receivers and `cls` for class receivers including `__new__`. Exclude only those receiver positions. A static method has no receiver exemption. One parity covers positional-only, ordinary, variadic, keyword-only and variadic keyword names together. Separators `/` and `*` add nothing. `args` and `kwargs` each count one. Defaults and annotations create no groups.
* Count each unpacked target including starred targets, loop and comprehension variables, `with ... as`, exception aliases, assignment expressions and pattern captures. An explicitly chosen value import alias counts. Preserve imported types as types. A mapping key, dotted value pattern or `case _` binds nothing. Exclude `_` only for deliberate discards. Ordinary assignment to `_` still stores a value.
* Check each comprehension's iteration targets in their own scope. A walrus target belongs to the scope Python actually binds it in. Match captures and loop variables can remain visible after their block. Never assume a failed match established a binding.
* Keep exact externally consumed keyword names, fixture names, wire keys and framework hooks. Count imposed variable names as context for flexible peers. A decorator registering an arbitrary function under a string leaves its Python name free. Use explicit mappings at a real serialization boundary.

`start_date, end_date` is an even pair. A lone `zone` following it fails even across a required gap. `time_zone` fits a real time zone. `current_user_time_zone` exceeds three. In `def move(self, source_path, destination_path, *, overwrite)` the last parameter breaks the even list. A precise `replace_existing` restores it when that is the actual behaviour.

# Annotations And Assignment

Annotate function parameters and returns including `-> None`, public attributes, dataclass fields, constants and module contracts. Omit obvious `self` and `cls` annotations unless needed for precise typing. Use supported syntax for the project's minimum interpreter and type checker. For an async function annotate the awaited result. Use iterator or generator contracts for yielded values. Type parameters form a distinct type domain. Reserve `T` for a single clear role.

Use explicit local annotations unless the initialiser already makes the exact type evident through a literal, constructor or typed operation, or the syntax has no annotation position such as tuple unpacking. Specify empty containers, ambiguous unions, sentinel states and intended abstractions. Narrow `object` or an explicit union before use. Keep `Any` confined to unavoidable dynamic edges. A cast performs no runtime validation.

Python has no general immutable local declaration. Bind once by default and use `Final` for genuine static non-reassignment contracts. Neither `Final` nor uppercase spelling freezes a value. Avoid mutable defaults. Use a factory for per-instance containers and a sentinel when explicit `None` differs from omission.

For [statement spacing](../code-style.md#statement-spacing), classify the first local binding as an immutable declaration if never rebound, otherwise as mutable. An annotation without a value is a declaration. A subsequent initialising write is an assignment. Count a simultaneous unpack as one statement, mutable if a new target is rebound. A write solely to existing targets, attributes or subscripts is an assignment. For mixed unpacking with new locals use declaration spacing. Never split a swap or duplicate the source expression.

# Imports And Layout

Preserve shebang, encoding declaration and module docstring order. Place future imports first after the docstring, then standard library, third-party and project groups separated by one blank line. Sort within groups where execution order permits. Prefer explicit imports, use aliases for genuine ambiguity and avoid wildcard imports. Keep type-checking-only imports out of runtime paths only after checking annotation evaluation and reflection.

Use four spaces per level, LF and 120 characters. Separate top-level function and class definitions from neighbouring top-level declarations by two blank lines, including their attached decorators. This Python-specific structural rule never doubles executable statement gaps. Use one blank line between methods and between nested definitions and sibling statements. Keep related fields together. Put one decorator per line immediately above its owner in application-preserving order. A docstring starts its suite. Separate it from following executable statements by one blank line.

Keep non-empty suites indented on following lines. Use `pass` for a genuinely empty required suite and `...` for a declaration-only stub or protocol body. Never pad suite edges. Keep `elif`, `else`, `except`, `except*` and `finally` joined to their owning compound at the correct indentation. Align `case` clauses one level inside `match`. Keep adjacent clauses compact. Apply statement spacing inside each suite.

Use implicit continuation inside delimiters. Keep the first wrapped `if` or `elif` operand beside the opening parenthesis, trail binary operators there and align the closing `):` with the keyword. Lead binary continuations elsewhere including `while`. Keep `is not` and `not in` intact. Parenthesise mixed `and` and `or`. Lead wrapped conditional expression continuations with `if` and `else`. Never use backslashes to force layout.

Expand lists, imports, arguments and signatures one item per continuation line, with an aligned closer and a trailing comma where it preserves syntax and meaning. Preserve singleton tuple commas. Never turn a generator into a tuple. Use `name: Type = default` for annotated defaults, `name=default` otherwise and `name=value` for keyword calls. Preserve string contents and f-string evaluation.

# Guards And Iteration

Resolve assignment spacing by the first actual target. Distinguish local, parameter, explicit `self` or `cls`, module and type receivers. For an awaited call use the underlying operation. Separate `return`, `raise`, `break`, `continue`, standalone `yield` and `yield from` from preceding siblings. A yield suspends and can resume. Never simplify it as an unconditional exit. A `with` or `try` chain forms one compound statement. Preserve loop `else` semantics and exception scope.

```python
from collections.abc import Iterable, Iterator


def active_labels(labels: Iterable[str]) -> Iterator[str]:
    for label in labels:
        cleaned = label.strip()

        if not cleaned:
            continue

        yield cleaned
```

Use a comprehension for a direct projection or filter. Use an explicit loop for procedural work, error handling or competing conditions. Keep each expanded `for` and `if` clause on its own continuation line. Choose eager collections for snapshots or repeated traversal and generators for deliberate single-pass consumption. Never introduce a lazy boundary that changes resource lifetime or error timing.

Use `is None` when false, zero or an empty collection is valid. Preserve short-circuiting, chained comparison evaluation and overloaded truth tests. Extract repeated equivalent property reads within their stable scope. Descriptors, dynamic attribute lookup, iterators and reads across `await` or `yield` may perform distinct work.

# Review Checklist

- Recount every changed target, keyword list, property, decorator and sector. Apply the general test naming exemption only to test code. Production fixtures and helpers retain production rules when shipped as application code.
- Check scope, annotation evaluation, descriptor access, indentation, decorator order, guards, laziness and transfer spacing. Preserve comments and significant literal content.
- Use Ruff, Black and type checkers only for compatible checks and fixes. Configure supported width and target syntax. Exclude conflicting formatting narrowly, including forced operator movement or erased semantic gaps. Never infer parity, ownership or equivalence from a clean run.
- Complete the [Python design review](design-patterns.md#review-checklist).
