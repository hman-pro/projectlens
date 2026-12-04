"""Order service code that reaches shop-lib's helpers through declared types
(spec 005 User Story 3): a typed parameter, an annotated local and an
annotated module-level name are typed ways in (way 3, FR-007); a parameter
without an annotation is not (FR-009)."""

from shop_lib.db import MainDb


def open_store():
    return None


# A typed parameter (scenario 3.1): find_user is MainDb's.
def sync_user(store: MainDb, user_id):
    return store.find_user(user_id)  # expect: read inferred main users repo=shop-lib via=MainDb.find_user hops=1


# An annotated local: the declared type bounds the untyped value (FR-004).
def store_typed_local(user):
    db: MainDb = open_store()
    db.save_user(user)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1


# An annotated module-level name: way 3, not way 5. By name, orders_svc.cache's
# InvoiceCache.list_invoices would be a second candidate; the type pins MainDb's.
typed_db: MainDb = open_store()


def invoices_typed():
    return typed_db.list_invoices()  # expect: read inferred main invoices repo=shop-lib via=MainDb.list_invoices hops=1


# A parameter without an annotation (scenario 3.3): neither linked nor counted.
def sync_untyped(store, user_id):
    return store.find_user(user_id)  # expect: none
