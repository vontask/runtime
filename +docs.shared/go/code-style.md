# Code Style

Apply [general code style](../code-style.md) and the [general](../design-patterns.md) and [Go](design-patterns.md) design rules when designing, writing, refactoring or reviewing Go. Only explicit Go differences below override general rules. Enforce binding lengths and function sectors first, exact type and module families and placement next, then layout. Apply every rule as you write new, generated or intentionally changed code. Leave unrelated legacy code alone. Idiom, convenience, readability and tool defaults never excuse violations.

# Annotated Contents

- [Function Sectors](#function-sectors) - **Mandatory:** Count receiver methods, package operations and factories in their actual families.
- [Binding Names](#binding-names) - **Mandatory:** Check receivers, short declarations, results and constants at declaration time.
- [Declarations And Types](#declarations-and-types) - **Mandatory:** Choose constants, inferred locals and zero values without hiding changes of type.
- [Layout And Spacing](#layout-and-spacing) - **Mandatory:** Follow gofmt syntax while enforcing semantic statement boundaries.
- [Guards And Errors](#guards-and-errors) - **Mandatory:** Preserve error identity, evaluation order and cleanup.
- [Tests And Review](#tests-and-review) - **Mandatory:** Separate test exemptions from production contracts and check formatter limits.

# Function Sectors

Apply [sector precedence](../code-style.md#function-and-method-sectors) to names in source order. A receiver type owns its methods across files, including pointer and value receivers. A package owns free functions. Seek that family's established parity across files first. For adjacency use the same file and owner, preceding before following. Without neighbours use surrounding types and package conventions. File sort order supplies no adjacency.

* Count exported and private operations, interface methods, handwritten accessors and named callbacks. Keep required interface names such as `Read` and `ServeHTTP` and count them as local context. Between those two with no stronger family, take odd parity from `Read`. Below `ServeHTTP` take even.
* Go has no constructor declaration. Count `New`, `NewClient` and `NewFileStore` as functions in their respective factory families. Count every word including `New`. Never mix those shapes arbitrarily. Functions have no three-word cap.
* Skip prescribed `main` and `init` hooks, promoted methods without declarations and anonymous literals. A variable holding a function still has binding rules. When it names an operation, satisfy its sector too.
* Explicit getter and setter methods participate. Preserve a contracted pair even across parities. Never manufacture getters for plain fields or rename a contract to change neighbouring context.

# Binding Names

Use MixedCaps with an uppercase initial for exports and lowercase otherwise, including constants. Preserve established Go initialisms (`ID`, `HTTP`, `URL`, `JSON` and `UUID`, lowercase at the start of private names). This overrides general acronym casing only. Count `userID` as two, `HTTPServerID` as three. Keep Australian vocabulary. Never change export visibility to fix spelling. Preserve external field names through tags where the format supports them.

Apply [binding parity](../code-style.md#binding-parity) including singleton inheritance and the three-word maximum. Count each name in shared-type parameters, grouped declarations, struct fields, constants including `iota` entries, package variables, locals, range clauses, type switches, receive clauses and function literals. A tag, pointer or variadic marker contributes nothing. An embedded field's name comes from its type. Preserve it and count it as field context. Never embed to escape a name.

* One input list has one parity, including `ctx`. A named result list has its own single parity. Use unnamed results unless names distinguish meanings or deferred handling needs them. Avoid naked returns. Type parameters form a separate type list. Use `T` for a simple element or descriptive names for distinct roles.
* A receiver is a separate binding. Use the same short meaningful noun for every method of that type, such as `store` for `FileStore`. Never use `this`, `self` or an arbitrary letter. Conventional `ctx`, `err` and `ok` each count as one. Use `_` only for a deliberate discard and omit it from counts.
* Count all new names in a multiple declaration together. In `record, err :=` a reused same-block `err` retains its original declaration and constrains the pair. Check inner blocks for accidental shadowing. `recordID, err :=` mixes two and one. A blank line before the pair cannot repair it. `lastStoredRecordID` exceeds three even in an even group.
* With adjacent related `minSize` and `maxSize`, a lone following `timeout` fails even across a required gap. Use a precise two-word name such as `readTimeout` for an actual read deadline. Never add a generic suffix or invent a second setting.

# Declarations And Types

Use `const` for fixed representable constants. Go has no read-only variable declaration for runtime values. Bind once unless reassignment is needed. Use `:=` for initialised locals with evident intended types, including multiple results. Use `var` for zero values and explicit widths, interfaces or other meaningful type choices. Check default types of untyped constants, narrowing conversions, overflow and nil versus empty collections. Never take a pointer to an interface to obtain polymorphism.

Group related package declarations with `const (...)` or `var (...)`, one specification per line. Preserve dependency order, omitted constant expressions and the position of `iota`, including reserved values. Separate independent declarations, functions, types and field sections by one blank line. Keep related fields adjacent, one per line with their tags. Keep interface signatures separate by one blank line. Use keyed struct literals for domain values. Check defaults when fields are added.

# Layout And Spacing

Use the project toolchain's `gofmt` output. Its tabs for indentation, column alignment, token spacing, comment formatting and required delimiter placement override conflicting mechanical rules only. Count indentation at four columns per level for the 120-column budget. Wrap manually before formatting. Preserve build constraints, directive placement, cgo preambles and literal data. Separate package, imports and declarations by one blank line. Group standard imports before external and local imports, sorted within groups. Avoid dot imports. Alias only to resolve a real collision or ambiguous package identity. Document required side-effect imports.

Go inserts semicolons after completed operands. **Trail** wrapped binary operators and selector dots in every expression. Keep the opening brace on the header line, omit control parentheses and keep `} else {` joined. Keep mixed logical groups explicit. For expanded calls, signatures, type parameter lists and composite literals use one item per continuation line, a final comma and an aligned closer. Preserve meaningful data rows. Keep the brace with the closing signature and results.

Apply the [statement matrix](../code-style.md#statement-spacing) inside each block and case. Classify `:=` as one declaration even with reuse. Treat a runtime declaration as mutable for spacing when its new bindings are reassigned, otherwise as immutable. A standalone `=`, compound write or increment is an assignment. Resolve the first non-blank target, distinguishing receiver, parameter, local and package state. For `go` and `defer` classify the underlying call as ordinary. Sends are ordinary channel operations. A header initialiser belongs to its control statement. Keep adjacent case labels compact and separate transfers including `fallthrough` from preceding siblings. Preserve labelled targets.

The locals `limited` and `cancel` below form an odd pair. The declaration, deferred call, guard and return each require separation.

```go
func Check(ctx context.Context, timeout time.Duration, probe func(context.Context) error) error {
	limited, cancel := context.WithTimeout(ctx, timeout)

	defer cancel()

	if err := probe(limited); err != nil {
		return fmt.Errorf("check readiness: %w", err)
	}

	return nil
}
```

# Guards And Errors

Check errors before consuming results except when the API explicitly returns useful partial progress. For a reader process returned bytes before handling a simultaneous end or failure. Use short guards, preserve short-circuit order and avoid a trailing `else` after a transfer. Use the comma-ok form where a zero value and absence differ.

Return errors for expected failure. Add operation context once at a meaningful boundary. Use `%w` when callers may inspect the cause with `errors.Is` or `errors.As`. Translate private implementation failures where exposing the cause would bind the API to them. Never compare error strings or return a typed nil pointer as a successful error interface. Handle or propagate each failure, including consequential flush and close errors. Reserve panic for broken invariants. Recover only at a defined containment boundary in the panicking goroutine.

Extract equivalent repeated method or field reads in the narrowest safe scope. Never merge separate channel receives, time observations, atomic loads or reads separated by mutation, a lock boundary or a callback that can change the answer.

# Tests And Review

Keep tests in `_test.go`, using the external test package for public behaviour and the owning package for genuine internal access. Preserve required test, example, benchmark and fuzz signatures. Test declarations and bindings have the general naming-length exemption. Production helpers retain every rule. Give table cases meaningful identities, isolate mutable fixtures, register cleanup with the owner and check captured loop variables against the module's Go version before running cases concurrently.

* Check `gofmt`, compiler and vet diagnostics for layout, typing, format strings and copied locks. None decides whether a field section or operation family is genuine.
* Recount changed bindings including captures and mixed declarations. Resolve sectors, export changes, shadowing, guards, repeated reads and semantic gaps manually. Do not apply automatic rewrites that change evaluation or cleanup.
* Complete the [Go design review](design-patterns.md#review-checklist) for ownership and public contracts.
