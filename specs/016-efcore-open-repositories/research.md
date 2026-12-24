# Research: SQL Tables Through Generic Repositories Used Without a Subclass

Settled from the code of specs 014 and 015 and the source of SimplCommerce.

## R1. A use is a walk of the function it leads to

**Decision**: where the reader evaluates a call, property or indexer on an object, and the object's declared
type is a generic type of the member and not the object walked, it walks the body of the function behind it
in a walker of its own. The class's parameters are bound to the use's arguments. Accesses that walker
records are moved to the caller: the use's line, the function as `via`, once per place of the source. The value the body
returns is the value of the call.

**Rationale**: the returned query keeps pointing at the moved access, so everything spec 014 does with a
query or a loaded row in the caller works unchanged: this is all of FR-007.

**Alternatives**: a table of effects per repository function (reads, writes, hands out): cheap, but it has to
describe returned rows, tracking and passed rows again. Making the uses more closing "classes" of spec 015's
second pass: that lists the base function, not the caller.

## R2. Which accesses are the entity's

**Decision**: a third way a type parameter can be bound, `bindUse`, beside *inherited* and *closed*. The
instance walked carries the arguments the use names, and a parameter bound to one of them, at any level of
the class chain, gets the mark. Moved are accesses with that mark, those of a second pass (*closed*), and
those to an entity that is still open at the use. All others, a fixed table for example, are the repository
function's own.

A function is entered only when a parameter of its **own** class stands for an argument of the use. An
override in `OrderRepository`, or a function of a class that closes the parameter itself, is not (FR-001,
FR-003): it is listed itself.

## R3. Parameters of the function walked

**Decision**: a parameter has its declared type with the entity bound, and takes from the argument only
whether it is a loaded row and from where. **Rationale**: `db.Remove(entity)` must be an access to the
entity of the use, whatever the reader knows about the argument, and `SoftDelete(order)` must change the
caller's row (FR-008).

## R4. From the interface to the class

**Decision**: per declared type and arguments, once per member: the steps of FR-009. Registrations are read
from the syntax of the files that name the interface: a call or a construction whose type arguments or `typeof`
arguments name both types, and `RegisterGeneric(..)`/`RegisterType<..>()` with `.As(..)` further out in the
same chain. The class's arguments are found by matching the interface, as the class's base lists show it,
with the use's arguments; a mismatch (`long` for `string`) rules the class out. A class whose function is
being walked is left out, so a decorator leads to what it wraps.

**Alternatives**: spec 012's dispatch facts: they ignore type arguments and registrations.

## R5. Several classes

**Decision**: classes whose function makes no access of R2 are dropped. If more than one is left, their
accesses become one, with the directions all share and the contexts of all; the returned values merge and
point at it when each class returns some. No candidate cap applies: agreement does not depend on the number.

## R6. Which files are walked

**Decision**: after spec 014's search ends, every generic class in a file it found is a possible repository,
with its generic descendants and the generic types they implement. The files that name one are added and
searched in turn, and a type that gives one out (`uow.Repository<Order>()`) carries it on as a type that gives a
context does.

**Cost**: more files parsed. SC-007 measures it.

## R7. What still counts

**Decision**: a listed use notes every generic class on the way. `closeBases` skips the held accesses of
those classes. A use of an open entity gives one held or `generic_entity` access per place; other reasons
count once per place too.

## R8. The written type of a local

**Decision**: `IRepository<Order> r = new OrderRepository(db)` holds its written type when that is a generic
type of the member, also after a later assignment (FR-002). All other locals stay as in spec 014, which
prefers the value.

## R9. Measurement

Fixed before the reader changed, in the gitignored kit `local/efcore-eval/`: `oracle/uses016.tsv` (with its hash
and date), 384 triples of function, table and direction from SimplCommerce, by a script that shares no code with
the reader and covers all 483 calls. 17 more pairs, in a module the solution leaves out, have entities no
snapshot maps. Baseline accesses: `out-015/`.
