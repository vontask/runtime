# Design Patterns

Apply [general design patterns](../design-patterns.md), [general code style](../code-style.md) and [Python code style](code-style.md) when designing, writing, refactoring or reviewing Python. Only explicit Python differences below override general rules. Enforce binding lengths and function sectors first, exact type and module families and placement next, then layout. Apply every rule as you write new, generated or intentionally changed code. Leave unrelated legacy code alone. Idiom, convenience, readability and tool defaults never excuse violations.

# Annotated Contents

- [Packages And Entry Points](#packages-and-entry-points) - **Mandatory:** Give applications, libraries and scripts distinct ownership boundaries.
- [Models And Construction](#models-and-construction) - **Mandatory:** Make equality, mutability and validation deliberate.
- [Contracts And Composition](#contracts-and-composition) - **Mandatory:** Choose functions, protocols and abstract bases by required behaviour.
- [Services And Registration](#services-and-registration) - **Mandatory:** Centralise registration policy and make shared lifetimes explicit.
- [Resources And Exceptions](#resources-and-exceptions) - **Mandatory:** Specify ownership through completion, early exit and partial failure.
- [Async Ownership](#async-ownership) - **Mandatory:** Bound work and propagate cancellation to the responsible caller.
- [Scripts And Commands](#scripts-and-commands) - **Mandatory:** Keep imports inert and command behaviour predictable.
- [Review Checklist](#review-checklist) - **Mandatory:** Confirm API shape, import safety and deterministic cleanup.

# Packages And Entry Points

Organise applications by domain. Keep central rules, state transitions and value types beside their owner. Nest distinct concerns below that domain. Place database, HTTP and filesystem adapters at the boundary that implements the domain's needs. Avoid importing a command, framework or concrete adapter back into the model. Keep cross-domain infrastructure at the top level only under the [general infrastructure criteria](../design-patterns.md#top-level-infrastructure).

A library exposes capabilities through stable documented imports. Keep `__init__.py` small and re-export deliberately. Use `__all__` to describe an intentional public surface where needed. Never rely on it for access control. Preserve supported import paths, keyword arguments, exceptions and serialization identities when moving declarations. Keep optional dependencies at the capability boundary. Never hide a circular ownership problem with arbitrary local imports or catch an unrelated import failure as an absent optional dependency.

Apply [exact family counts](../design-patterns.md#type-and-module-naming) to sibling packages, modules, classes, exceptions, protocols and named aliases by role. A distribution name and its import name can differ. Count the authored module stem, ignoring privacy underscores and imposed filenames such as `__main__.py`. In a two-word adapter family `file_store.py` and `memory_store.py` fit. `remote_object_store.py` fails. `FileStore` and `MemoryStore` separately establish a two-word implementation family ending in `Store`. Nested classes follow the general nested count. A function-local helper class cannot create an artificial submodule.

A single-purpose automation script may keep its operations in one module. Separate parsing, decisions and external effects even there. Move reusable work to an importable capability when it gains independent callers. Do not create a package hierarchy or service class merely to host a script.

# Models And Construction

Choose a dataclass for a record whose declared fields define its data contract. Decide on value equality, ordering, hashing, representation and mutation together. Exclude sensitive data from generated representations. Use `ClassVar` for actual class state and `default_factory` for independent mutable defaults. A frozen dataclass prevents ordinary reassignment without recursively freezing its contents. Avoid mutable hash keys and shared mutable defaults. A slots decision must preserve required inheritance, weak references and dynamic attributes.

Validate invariants during construction before publication. Use `__post_init__` for validation or derivation that depends on generated initialisation. Use an ordinary class for identity, controlled mutation or lifecycle that conflicts with generated behaviour. Keep expensive acquisition out of implicit property access and representation. Use a class method for a genuine alternative construction path that honours subclass construction.

```python
from dataclasses import dataclass


@dataclass(frozen=True)
class ScoreRange:
    minimum: int
    maximum: int

    def __post_init__(self) -> None:
        if self.minimum > self.maximum:
            raise ValueError("minimum exceeds maximum")

    def contains(self, score: int) -> bool:
        return self.minimum <= score <= self.maximum
```

The two fields form an odd group. The prescribed validation hook supplies no sector context. A generated constructor adds no handwritten operation. Keep the record's public keyword contract stable.

# Contracts And Composition

Use a module-level function for stateless operations. Keep domain functions with their feature and genuinely general functions in a capability module. Never manufacture a static utility class. A static method belongs on a type only when that type owns the API. A closure capturing mutable state or resources still needs explicit ownership.

Inject one callable for one operation. Use a `Protocol` for structural substitution when the consumer needs a set of operations. Keep it with the consumer unless a shared API owns it. Describe keyword names, positional restrictions, variance and mutability accurately. A read-only property can express observation without promising a writable attribute. Runtime protocol checks cannot establish full signature or semantic compatibility.

Use an abstract base class only for required nominal membership, common implementation or shared invariants. Preserve cooperative `super()` calls and method resolution order. Never inherit solely to reuse one function. Prefer composition for independently replaceable behaviour. Use generic parameters for real input and output relationships. Use `TypedDict` for shaped dictionaries where keys are the contract and validate external data separately.

```python
from typing import Protocol


class LabelSource(Protocol):
    def lookup(self, key: str) -> str | None:
        ...


def require_label(source: LabelSource, key: str) -> str:
    label = source.lookup(key)

    if label is None:
        raise KeyError(key)

    return label
```

A source need not inherit the protocol. The lookup executes once and an empty label remains valid. The function borrows the source. It has no authority to close it.

# Services And Registration

Apply the [100-line service rule](../design-patterns.md#service-granularity) to the complete responsibility whether expressed as a class, closure or module. Fold small related operations into the existing owner. Never split by method count or hide a second service in module globals. Build long-lived clients once per application or command invocation and inject them. Keep transactions and per-user state within their own lifetimes. Module caching, class attributes, default arguments and unbounded function caches are never substitute lifecycle managers.

For a registered family each implementation supplies its key and behaviour. The entry point supplies instances to one contract-owned builder. Validate keys and duplicates before exposing lookup. Keep construction failures local and release partial acquisitions. A registry must never import concrete classes to discover them. Do not use subclass enumeration, import scans, metaclasses, `__init_subclass__` or decorator mutations to imitate inherited registration. A real framework contract owns only its required integration. Never duplicate it in each implementation or add a fallback registration path.

Use decorators for deliberate call contracts. Preserve the wrapped signature, return type, metadata, descriptor binding and synchronous, coroutine or generator semantics. Use `functools.wraps` for forwarding wrappers and `ParamSpec` where supported for argument forwarding. Check decorator order. Expressions evaluate at definition time and wrappers apply from the innermost out. Never start work or open resources simply because a decorated module was imported.

# Resources And Exceptions

Prefer `with` and `async with` for owned lifetimes. Pass borrowed streams, connections and clients without closing them. Use `ExitStack` or `AsyncExitStack` for dynamic acquisition. Register cleanup immediately after each success and transfer it only through an explicit contract. An entry method that fails must clean up its own partial acquisition. Do not rely on a later exit hook, garbage collection or a destructor.

A generator that yields inside a context keeps that context open while suspended. Keep consumption inside the owning scope, expose a context-managed iterator or give the caller a documented deterministic close path. Early loop exit alone cannot guarantee cleanup. For generator-based context managers yield exactly once on successful entry and restore state in `finally`. Never suppress a body exception unintentionally.

Catch the narrowest exception around the operation expected to fail. Use `else` to keep unrelated work outside the catch and `finally` for unconditional release. Use bare `raise` for propagation and `raise ... from ...` for translation. Preserve actionable context without disclosing secrets. Define which cleanup failures callers must observe. Never return from `finally` to mask an active failure. Avoid blanket catches of process exit, interruption and cancellation. Log once at the responsible boundary.

# Async Ownership

Keep event-loop creation at a synchronous entry point. Offer an awaitable API to callers already running a loop. Use structured task groups on supported versions for children sharing a lifetime. Account for sibling cancellation and grouped exceptions. For independent failures choose an explicit settlement policy. Retain and observe every longer-lived task. Bound task creation and queue capacity before accepting unbounded input.

Propagate cancellation after cleanup. Await owned children before releasing their dependencies. Use timeouts at the operation boundary and preserve the caller's remaining budget. Offload blocking operations to an appropriate bounded executor. Cancelling an await does not necessarily stop a running thread or subprocess. Arrange cooperative shutdown or explicit termination and reap owned processes. Never block the event loop on a synchronous lock or hold a lock across unrelated awaits.

# Scripts And Commands

Put argument parsing, configuration precedence, logging setup and process status translation at the entry point. Accept arguments explicitly for reusable command logic. Keep `__main__.py` or the `if __name__ == "__main__"` guard thin. Return a documented integer status from the command and raise `SystemExit` only at the process boundary after cleanup. A library raises domain exceptions or returns results. It must never parse the caller's arguments, configure global logging or exit at import.

Keep machine-readable results on stdout and diagnostics on stderr. Specify encoding, path base, overwrite behaviour and partial-failure semantics. Validate before mutation. Preserve existing data when an operation fails. Use argument vectors for subprocesses, check status and bound waits. Keep secrets out of diagnostics. Make retries conditional on idempotence and report partial completion accurately.

This command accepts a single non-empty label. The function borrows its output stream. The guard owns process termination and importing the module performs no command work.

```python
import sys
from collections.abc import Sequence
from typing import TextIO


def main(arguments: Sequence[str], output: TextIO) -> int:
    if len(arguments) != 1:
        return 2

    label = arguments[0].strip()

    if not label:
        return 2

    print(label, file=output)

    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:], sys.stdout))
```

# Review Checklist

Complete the [general review](../design-patterns.md#review-checklist) and [Python style review](code-style.md#review-checklist).

- Reconcile exact module and type families, public imports, dependency direction, service size and the single registration owner.
- Check dataclass defaults, equality, hashing, representation, protocol compatibility and decorator evaluation. Identify the owner of captured state.
- Trace normal completion, acquisition failure, early iterator exit, exception chains, cancellation and process status. Check that importing a command cannot run it.
