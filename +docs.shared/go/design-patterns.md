# Design Patterns

Apply [general design patterns](../design-patterns.md), [general code style](../code-style.md) and [Go code style](code-style.md) when designing, writing, refactoring or reviewing Go. Only explicit Go differences below override general rules. Enforce binding lengths and function sectors first, exact type and module families and placement next, then layout. Apply every rule as you write new, generated or intentionally changed code. Leave unrelated legacy code alone. Idiom, convenience, readability and tool defaults never excuse violations.

# Annotated Contents

- [Packages And Families](#packages-and-families) - **Mandatory:** Establish domain ownership, import direction and exact sibling counts.
- [Values And Construction](#values-and-construction) - **Mandatory:** Choose usable zero values, pointer semantics and explicit dependencies.
- [Interfaces And Generics](#interfaces-and-generics) - **Mandatory:** Keep contracts with consumers and constrain reusable algorithms.
- [Composition And Registration](#composition-and-registration) - **Mandatory:** Centralise family policy without global registries or discovery.
- [Context And Resources](#context-and-resources) - **Mandatory:** Carry cancellation through calls and close only owned resources.
- [Concurrency And Shutdown](#concurrency-and-shutdown) - **Mandatory:** Bound workers, define channel ownership and protect invariants.
- [Review Checklist](#review-checklist) - **Mandatory:** Confirm package boundaries, value semantics and every concurrent lifetime.

# Packages And Families

Distinguish a Go module (versioned import path and dependency boundary), an application domain and a package (compilation and visibility boundary). One domain may have several packages. Never create a `go.mod` per role or mirror a class hierarchy with directories. Put executable wiring in `package main`, normally under `cmd/<command>` for multiple binaries. Keep application-only domains under the appropriate `internal` boundary. Library packages expose capabilities through stable import paths. Keep private implementation detail internal. Preserve major-version paths and build constraints.

Choose short lower-case package nouns without underscores or mixed capitals. Prefer one word. Count actual vocabulary even when lower case joins words. Apply [exact sibling families](../design-patterns.md#type-and-module-naming) separately to peer modules, packages and named types in the same role. Exclude imposed path version and platform file suffixes. A source file splits a package without introducing a new owner. Check all supported build variants. A function-local type belongs to its lexical scope. Go has no nested member types. Embedding creates no nested naming family.

For example, `internal/orders` owns order rules, `internal/orders/postgres` implements storage and `cmd/worker` supplies dependencies. The domain must not import its adapter. In a library, `encoding/csv` and `encoding/json` would be peer capabilities. Add a subpackage for a distinct concern, never to hide an inconsistent name. Avoid stuttering such as `orders.OrderOrderStore`. In a storage implementation family `FileStore` and `MemoryStore` require two words ending in `Store`. `RemoteObjectStore` fails despite sharing the suffix.

# Values And Construction

Use a struct for related state and methods for behaviour dependent on its invariants. Prefer a usable zero value when all operations can honour it. Otherwise provide a factory establishing required dependencies and validating inputs before publication. Return an error for fallible setup, release partial acquisitions in reverse order and specify whether a failed call took ownership. Keep required dependencies explicit. Functional options are for genuinely optional independent choices. Define defaults, order and duplicate handling. Never use options to conceal mandatory inputs.

Use value receivers for small copy-safe values and pointer receivers for mutation, identity or state that cannot be copied. Keep the receiver choice consistent for the type. Review both method sets, interface satisfaction, nil behaviour and method values that capture a receiver. Never copy a used mutex, wait group or other non-copyable state through assignment, range, parameter passing or return. A copied slice or map still shares storage. Define who may retain or mutate returned data and copy where isolation is part of the contract.

Use named fields for collaborators. Embed only when method promotion and the enlarged public method set are intended. Check name collisions, nil embedded pointers and future API changes. An embedded method acts on its own receiver. It supplies no virtual dispatch to the outer type.

# Interfaces And Generics

Define the smallest behaviour the consumer needs. Accept a function for one operation that needs no other contract. Use a consumer-owned interface for substitutable behaviour and return concrete values when callers need the concrete capability. Keep an interface in a shared API only when that API owns the abstraction. Do not duplicate every struct as an interface or export private adapter details. Document ordering, partial results, concurrency and errors alongside signatures.

Use type parameters when an operation preserves a relationship between types across callers. Constrain only operations actually used. Use `comparable` for keys requiring equality, considering the dynamic contents of interface keys. Keep constraint-only type sets out of runtime value positions. Avoid `any` plus switches where a type parameter or a small behavioural interface expresses the contract. Prefer a concrete operation for one model. Distinguish a defined type with its own identity from an alias that preserves identity.

# Composition And Registration

Construct concrete dependencies once at the executable boundary and pass them into consumers. A shared client belongs to that application instance. A request borrows it. Never resolve dependencies through mutable package variables, a singleton accessor or context values. Apply [service granularity](../design-patterns.md#service-granularity), including the 100-line rule, to a service's complete behaviour across files. A method set or closure with dependencies still has an owner.

For a fixed family, implementations supply identity and behaviour. The composition root supplies instances to one family-owned construction path. Validate missing or duplicate identities before exposing the result. The registry knows only the contract. For a static choice with no registration lifecycle use direct injection. Never emulate an inherited hook with `init`, reflection, blank imports or a service switch naming every implementation.

The following package fragment borrows non-nil implementations. Construction publishes no partial map. The caller retains resource ownership.

```go
type Encoder interface {
	Name() string

	Encode([]byte) ([]byte, error)
}

func Index(encoders []Encoder) (map[string]Encoder, error) {
	index := make(map[string]Encoder, len(encoders))

	for _, encoder := range encoders {
		name := encoder.Name()

		if name == "" {
			return nil, errors.New("missing encoder name")
		}

		if _, exists := index[name]; exists {
			return nil, fmt.Errorf("duplicate encoder %q", name)
		}

		index[name] = encoder
	}

	return index, nil
}
```

Put pure operations in package functions beside their domain. Move a genuinely reusable operation to its own capability package only when it has independent meaning. Never create an empty receiver, a generic `util` collection or a struct of function fields solely to group helpers. Keep constants beside the contract that defines them.

# Context And Resources

Accept `context.Context` first as `ctx` on cancellable request paths. Pass the caller's context through every dependent operation, including I/O and waits. Derive tighter deadlines where the operation owns a budget and invoke the returned cancellation function on every path. Create root contexts at true lifetime boundaries. Never replace an inconvenient cancellation with `context.Background()`, pass nil or store request contexts in long-lived structs. Reserve context values for request metadata under collision-resistant typed keys.

Document acquisition, transfer and close responsibility. Defer release immediately after successful acquisition in the scope that owns it. A defer runs at function exit. Bound per-item lifetimes inside loops and account for argument evaluation at defer time. On write paths check flush and close errors, preserve the primary failure and report secondary failures according to the API. Keep process exit in the outer entry point after cleanup. A library must never terminate its caller.

# Concurrency And Shutdown

Every goroutine needs an owner, an exit condition, a failure path and a join. Bound concurrency before spawning. Stop new work on failure, signal cancellation, unblock producers and consumers and wait for completion before releasing shared resources. Register work before waiting can observe completion. Avoid retaining loop variables or pooled buffers across iterations. A cancelled context alone cannot interrupt an operation that never observes it.

* Use a channel for transfer or coordination. Restrict direction in signatures. Specify capacity, backpressure and behaviour when full. A buffer cannot repair a missing consumer. For blocking sends and receives provide cancellation or prove the peer must progress.
* Only the sending owner closes a stream when end-of-stream is meaningful. With several senders coordinate closure after all sends finish. Check the receive boolean where closure matters. A closed receive remains ready in `select`. Disable completed inputs or exit. Never assume cancellation wins among ready cases.
* Use a mutex for shared invariants. Define the protected fields and lock order, keep critical sections short and release on every path. Never wait for a worker while holding a lock it needs. Reserve atomics for independent state or a fully defined publication protocol. Protect compound operations together.
* Shutdown must handle partial startup and repeated calls according to an explicit contract. Cancel or drain work according to delivery guarantees, join workers, then close borrowed dependencies at their actual owner.

The caller below owns the input and the goroutine running the pump. The pump is the sole output sender and owns output closure. Both waits observe cancellation. A value already received may be discarded on cancellation, so this contract is suitable only for a stream that permits that loss.

```go
func Forward[T any](ctx context.Context, input <-chan T, output chan<- T) error {
	defer close(output)

	done := ctx.Done()

	for {
		select {
		case <-done:
			return ctx.Err()
		case value, open := <-input:
			if !open {
				return nil
			}

			select {
			case <-done:
				return ctx.Err()
			case output <- value:
			}
		}
	}
}
```

The three inputs and the two receive bindings are separate odd groups. The stable cancellation channel is extracted once. The error is observed only when cancellation wins a selection.

# Review Checklist

Complete the [general review](../design-patterns.md#review-checklist) and [Go style checks](code-style.md#tests-and-review).

- Check each package's role, import direction, exact module and type vocabulary, service size and visibility across build variants.
- Check zero and nil values, constructor failure, receiver copies, promoted methods, aliases, generic constraints and ownership of mutable results.
- Trace one registration path, each context and resource transfer, every blocked send or receive, worker failure, lock ordering and shutdown. Reject hidden startup state and unjoined work.
