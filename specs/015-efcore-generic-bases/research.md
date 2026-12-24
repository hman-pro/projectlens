# Research: SQL Tables Through Generic Base Classes

What a trial build and the code of spec 014 settled. Numbers are from bitwarden-server.

## R1. How a type parameter was bound

**Decision**: `tref.viaParam` (yes or no) becomes `tref.bind` with four values:

| Value | Set when | A set of it is |
|---|---|---|
| none | the type is written out | as in spec 014 |
| outside | a reference binds it (`Repository<Order> r; r.Table`) | `generic_entity` |
| inherited | a base list of the walked class's own chain binds it | attached, `inferred` |
| closed | the closing class of a second-pass walk binds it | attached, `inferred`, a base function's |

`instance.self` marks the object a walk is about. `ancestry` hands it on, so `this.Table`, `Table`,
`base.Table` and the getters they lead to bind as inherited, and any other receiver as outside. The value
made from such a type carries the mark into the access.

**Rationale**: dropping the mark altogether (the trial build) also attached code outside the chain, and
as `extracted`.

**Alternatives**: deciding at the access whether its receiver was `this`: lost as soon as the set goes
through a variable or a getter.

## R2. Base functions: a second pass

**Decision**: the normal walk stays as it is, parameters open. A function in which it finds an access to
a type parameter of the function's own class is a *base function*. After all files are walked, each base
function is evaluated again per closing class, with the instance of its **own** class as `this`, its
parameters bound along the closing class's chain. Only accesses marked *closed* are kept; the others are
those the normal walk already gave.

**Rationale**: an entity bound to `Order` must resolve members, overloads and mutating methods of `Order`,
which patching the open result cannot do. With the closing class as `this`, its private members and
overloads would hide the base's.

**Rejected**: looking up abstract or overridden members of the base in the closing class. The type of the
member already gives the entity (FR-001); all it could add is which of several contexts is meant.

**Cost**: closing classes times base functions (about 260 short walks), so no sharing between closing
classes with equal arguments is needed.

## R3. Closing classes

**Decision**: for each class below a class with a base function, build its chain of base classes from its
own view, its parameters open. An argument written in its own base list that is no open parameter closes
the parameter it is bound to; further up, a parameter bound to a closed one is closed, and one that a
class in between wrote out is only inherited (that class closes it itself). This is the spec's definition
without comparing two chains.

A parameter still open in the chain of a class that is not abstract, or whose own class is not abstract,
can be used without a subclass (FR-009).

## R4. Overrides

**Decision**: from the base upwards to the closing class, the first class that declares the same signature
decides: with `override` the function is replaced, without it (`new`, or hiding by mistake) it is not. A
replaced function serves the class all the same when a function between them that is itself not replaced
calls it through `base`. Which overload a `base` call means is decided by the walker, evaluating the
calling function with a list that notes such calls; it looks at all overloads up the chain and notes all
that fit equally. An id has no value in the walk, so a literal, or a parameter of the calling function,
counts by its type; any other argument of a plain type leaves the overloads tied, and both stay listed.
`base.M` without a call notes every overload.

Signatures are equal when the parameter types are, with type arguments bound and `String` read as
`string` and a `using` alias as the type it names. `ref`, `out` and `in` count, and so does `?` on a value
type. An explicit interface implementation overrides nothing.

**Rationale**: only functions that are overridden need this, so it costs nothing on most code.

## R5. A stored set is no access

**Decision**: when a set of a type parameter, or a lambda giving one, is assigned to a member of the
function's own class or initialises a field, and nothing else happens to it, the access is dropped, in
both passes. Sets of a written type stay as they are (FR-013). A property that only exposes a set was no
access before.

## R6. Where the names of the closing classes live

**Decision**: `TableAccess.For []string`, stored as the edge property `for_classes`. When accesses of one
function to one table are merged into edges, every edge of that pair gets the union of the names, or none
if any access has none (FR-013). Answers merge edges again and apply the same rule.

Names are the class name with the classes around it; the namespace is added when two closing classes of
the member share it, and the project when they share that too (FR-014).

**Rationale**: names, not ids: one string per class keeps a base function's lines small, and
`get_symbol_context` accepts it. An edge per closing class would break "one edge per source, table and
type", which three answers rely on.

## R7. Counting gaps

**Decision**: accesses to a class's own type parameter are held back until the closing classes are known,
then count as `generic_entity` per R3. Everything else generic counts as before. Reasons from the second
pass (`unknown_model`, `raw_sql`, `no_table`, ...) count once per place and reason.

## R8. Trial numbers

With the mark dropped: 69 accesses more than `main`'s 1,277, none lost or changed, `generic_entity` from
67 to 11, and all 7 functions that spec 014's SC-005 missed.

## R9. Measurement

Fixed before the feature runs, kept in the gitignored kit `local/efcore-eval/`:

- pairs of base function and closing class, read from the source by a script that shares no code with the
  reader, overrides checked by hand, for bitwarden-server and SimplCommerce;
- `main`'s raw accesses and merged edges on all four codebases of spec 014 and SimplCommerce.

The blind sample is judged by agents that see file, line, function and, for a base function, the closing
class, but not the tool's answer.
