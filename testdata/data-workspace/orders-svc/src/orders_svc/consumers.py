"""Order service code that reaches shared containers only through shop-lib's
helpers (spec 004): one call per way in, the hop chains, and the calls that
must not be attributed."""

import json

import shop_lib.db as shop_db
from shop_lib import MainDb as PackageDb
from shop_lib import find_user_by_email as lookup_by_email
from shop_lib.admin import read_user_raw
from shop_lib.catalog import Containers
from shop_lib.db import ArchiveDb, MainDb, find_user_by_email
from shop_lib.groups import ArchivedGroupStore, GroupStore


# Way 1: an imported function.
def email_lookup(email):
    return find_user_by_email(email)  # expect: read inferred main users repo=shop-lib via=find_user_by_email hops=1


# A route handler calling the function above: one more hop.
def handle_email_request(request):
    return email_lookup(request)  # expect: read inferred main users repo=shop-lib via=find_user_by_email hops=2


# Way 2: a module qualifier bound by `import ... as`.
def email_lookup_qualified(email):
    return shop_db.find_user_by_email(email)  # expect: read inferred main users repo=shop-lib via=find_user_by_email hops=1


# Way 3: a local built with a constructor; the helper writes.
def store_user(user):
    db = MainDb(None)
    db.save_user(user)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1


# Way 4: a class imported through the package's re-export (shop_lib/__init__.py).
def merge_profile(user):
    db = PackageDb(None)
    return db.merge_user(user)  # expect: readwrite inferred main users repo=shop-lib via=MainDb.merge_user hops=1


# Way 4: a function re-exported through two packages and a wildcard
# (shop_lib -> shop_lib.api -> shop_lib.db).
def email_lookup_reexported(email):
    return lookup_by_email(email)  # expect: read inferred main users repo=shop-lib via=find_user_by_email hops=1


# A parameter without an annotation has no type (FR-009): not linked, although
# save_user is the one method of that name among the imported modules.
def store_user_with(repo, user):
    repo.save_user(user)  # expect: none


# A library function one hop from the helper that reads (scenario 1.4), and
# its callers here: 2, 3, then nothing at what would be 4.
def profile_for(user_id):
    db = MainDb(None)
    return db.load_profile(user_id)  # expect: read inferred main users repo=shop-lib via=MainDb.find_user calls=MainDb.load_profile hops=2


def profile_page(user_id):
    return profile_for(user_id)  # expect: read inferred main users repo=shop-lib via=MainDb.find_user calls=MainDb.load_profile hops=3


def profile_route(request):
    return profile_page(request)  # expect: none


# A library function two hops from the helper: 3 at the call, nothing beyond.
def account_for(user_id):
    db = MainDb(None)
    return db.load_account(user_id)  # expect: read inferred main users repo=shop-lib via=MainDb.find_user calls=MainDb.load_account hops=3


def account_route(request):
    return account_for(request)  # expect: none


# load_summary already sits 3 hops from find_user: nothing passes across.
def summary_for(user_id):
    db = MainDb(None)
    return db.load_summary(user_id)  # expect: none


# The vendored copy (excluded) also defines shop_lib.db.MainDb.find_user: the
# call reaches shop-lib's definition only, once.
def vendored_user(user_id):
    db = MainDb(None)
    return db.find_user(user_id)  # expect: read inferred main users repo=shop-lib via=MainDb.find_user hops=1


# A helper whose own access is ambiguous passes nothing (FR-008).
def raw_user(client, user_id):
    return read_user_raw(client, user_id)  # expect: none


# A helper that only references its container passes nothing (FR-008).
def describe_invoices(name):
    db = MainDb(None)
    return db.describe(name)  # expect: none


# Two imported classes define group_count, but a parameter (T026 c) is not counted.
def total_groups(store):
    return store.group_count()  # expect: none


# Its caller gets nothing either.
def group_totals():
    return [total_groups(s) for s in (GroupStore(), ArchivedGroupStore())]  # expect: none


# list_invoices is shop-lib's MainDb method and also orders_svc.cache's
# InvoiceCache method; a parameter (T026 c) is neither linked nor counted.
def invoices_from(source):
    return source.list_invoices()  # expect: none


# A consumer that names the container itself keeps its direct line only
# (FR-011), although the helper call comes first.
def user_with_direct_read(user_id):
    db = MainDb(None)
    db.find_user(user_id)  # expect: none
    return db.query(Containers.users, user_id)  # expect: read extracted main users


# shop_lib.db defines MainDb, the type named, but no flush: counted in the overview only.
def flush_users():
    db = MainDb(None)
    return db.flush()  # expect: unresolved 0


# json is no project of the workspace: not linked, not counted.
def encode_user(user):
    return json.dumps(user)  # expect: none


# Story 2: one function, two helpers, two containers (a read and a write).
# (Both are methods of shop-lib's MainDb, called on one constructed local.)
def archive_and_store(profile):
    shop = MainDb(None)
    groups = shop.list_archived_groups()  # expect: read inferred archive groups repo=shop-lib via=MainDb.list_archived_groups hops=1
    shop.save_user(profile)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1
    return groups


# Story 3: orders-svc names nothing in groups/main; it is a reader there only
# through this link.
def main_groups():
    shop = MainDb(None)
    return shop.list_groups()  # expect: read inferred main groups repo=shop-lib via=MainDb.list_groups hops=1


# Way 5 (T026 c): a `self.x` attribute; save_user is the one method of that
# name among the imported modules.
class UserService:
    def __init__(self, store):
        self.store = store

    def save(self, user):
        self.store.save_user(user)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1


# Way 5 (T026 c): a module-level name whose value no constructor gives.
shared_store = open_store()


def store_shared(user):
    shared_store.save_user(user)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1


# A function-local name with neither an annotation nor a constructor has no
# type (FR-009): not linked, although save_user is the one method of that name.
def store_built(user):
    built = build_store()
    built.save_user(user)  # expect: none


# Two imported classes define group_count, over two databases: unresolved
# (a `self.x` receiver, T026 c).
class GroupTotals:
    def __init__(self, store):
        self.store = store

    def group_total(self):
        return self.store.group_count()  # expect: unresolved 2 containers=main/groups,archive/groups


# A name imported from one of the service's own modules (T026 a) is a
# module-level name without a type, not a submodule orders_svc.deps.main_db.
from .deps import main_db  # noqa: E402


def user_from_shared(user_id):
    return main_db.find_user(user_id)  # expect: read inferred main users repo=shop-lib via=MainDb.find_user hops=1


# The same name calling list_invoices, which orders_svc.cache's InvoiceCache
# also defines (FR-003): unresolved.
def invoices_from_shared():
    return main_db.list_invoices()  # expect: unresolved 2 containers=main/invoices


# A call pinned to shop-lib's MainDb by its constructor (T026 b):
# orders_svc.cache's own list_invoices is no candidate of it.
def invoices_of():
    db = MainDb(None)
    return db.list_invoices()  # expect: read inferred main invoices repo=shop-lib via=MainDb.list_invoices hops=1


# shop_lib.db is the workspace's, but it defines no Missing type (T026 e):
# neither linked nor counted.
def missing_type():
    return shop_db.Missing.run()  # expect: none


# An object a library module binds, imported by name (T026 I-1): neither a
# module nor a type, so the call is matched against the methods of that
# module's types; find_user is MainDb's alone.
from shop_lib import default_db  # noqa: E402
from shop_lib.groups import default_groups  # noqa: E402


def user_from_default(user_id):
    return default_db.find_user(user_id)  # expect: read inferred main users repo=shop-lib via=MainDb.find_user hops=1


# Two classes of shop_lib.groups define group_count: unresolved.
def group_total_from_default():
    return default_groups.group_count()  # expect: unresolved 2 containers=main/groups,archive/groups


# A parameter named like a module-level name shadows it (T026 I-2): without
# an annotation it has no type, so not linked, although save_user is the one
# method of that name.
def store_shared_param(shared_store, user):
    shared_store.save_user(user)  # expect: none


# A receiver bound to more than one type gets one candidate per type that
# defines the method (T027, FR-002). Both group stores define group_count:
# through a conditional constructor, a reassignment or a union annotation,
# the call is unresolved.
def group_total_either(archived):
    either = ArchivedGroupStore() if archived else GroupStore()
    return either.group_count()  # expect: unresolved 2 containers=main/groups,archive/groups


def group_total_reassigned(archived):
    reassigned = GroupStore()
    if archived:
        reassigned = ArchivedGroupStore()
    return reassigned.group_count()  # expect: unresolved 2 containers=main/groups,archive/groups


def group_total_annotated():
    annotated: GroupStore | ArchivedGroupStore = GroupStore()
    return annotated.group_count()  # expect: unresolved 2 containers=main/groups,archive/groups


# Every bound type is a candidate (T027 fix round 1): ArchiveDb does not
# define find_user itself, so the call cannot be MainDb's alone.
def user_from_either(archived, user_id):
    either_db = ArchiveDb(None) if archived else MainDb(None)
    return either_db.find_user(user_id)  # expect: unresolved 2 containers=main/users


# None binds no type: the local holds a MainDb or nothing.
def store_user_if_fresh(user, fresh):
    fresh_db = None
    if fresh:
        fresh_db = MainDb(None)
    fresh_db.save_user(user)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1


# A parameter keeps whatever its caller passes: without an annotation it has
# no type, although its default is replaced by a MainDb.
def store_user_or_default(user, given_db=None):
    if given_db is None:
        given_db = MainDb(None)
    given_db.save_user(user)  # expect: none


# The service's own subclass inherits find_user from MainDb: its own type
# is a candidate too, so the call is unresolved, not MainDb's.
class LocalDb(MainDb):
    pass


def user_from_own_or_library(local, user_id):
    own_or_lib = LocalDb(None) if local else MainDb(None)
    return own_or_lib.find_user(user_id)  # expect: unresolved 2 containers=main/users


# A module-level name bound in branches (T027 fix round 1): two types.
ARCHIVED = False
if ARCHIVED:
    module_db = ArchiveDb(None)
else:
    module_db = MainDb(None)


def user_from_module_db(user_id):
    return module_db.find_user(user_id)  # expect: unresolved 2 containers=main/users


# One branch builds a MainDb, the other an unknown value: way 5, yet a
# known type beside an unknown one is two candidates.
if ARCHIVED:
    mixed_db = MainDb(None)
else:
    mixed_db = open_store()


def user_from_mixed_db(user_id):
    return mixed_db.find_user(user_id)  # expect: unresolved 2 containers=main/users


# A `self.x` field whose annotation is a union (T027 fix round 1): way 5,
# two candidates although only MainDb defines find_user.
class EitherUsers:
    db: ArchiveDb | MainDb

    def __init__(self, db):
        self.db = db

    def user(self, user_id):
        return self.db.find_user(user_id)  # expect: unresolved 2 containers=main/users


# A field assigned different types across the class's methods.
class SwitchingUsers:
    def __init__(self):
        self.store = MainDb(None)

    def archive(self):
        self.store = ArchiveDb(None)

    def user(self, user_id):
        return self.store.find_user(user_id)  # expect: unresolved 2 containers=main/users


# A field assigned from a parameter annotated with a union (T027 fix round
# 2): the field holds one of the union's types, so two candidates.
class UnionParamUsers:
    def __init__(self, cfg, db: ArchiveDb | MainDb):
        self.cfg = cfg
        self.param_db = db

    def user(self, user_id):
        return self.param_db.find_user(user_id)  # expect: unresolved 2 containers=main/users


# A field assigned a parameter annotated MainDb is typed MainDb (spec 005
# FR-001): MainDb's save_user, as by name before.
class SingleParamUsers:
    def __init__(self, db: MainDb):
        self.db = db

    def save(self, user):
        self.db.save_user(user)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1


# A subclass reassigns the field its base reads: two candidates.
class BaseUserReader:
    def __init__(self):
        self.reader_db = MainDb(None)

    def user(self, user_id):
        return self.reader_db.find_user(user_id)  # expect: unresolved 2 containers=main/users


class ArchiveUserReader(BaseUserReader):
    def __init__(self):
        super().__init__()
        self.reader_db = ArchiveDb(None)


# A field set through another object: a value of a type nobody wrote
# beside MainDb, so two candidates.
class HeldUsers:
    def __init__(self):
        self.held_db = MainDb(None)

    def user(self, user_id):
        return self.held_db.find_user(user_id)  # expect: unresolved 2 containers=main/users


def archive_held(holder):
    holder.held_db = ArchiveDb(None)
