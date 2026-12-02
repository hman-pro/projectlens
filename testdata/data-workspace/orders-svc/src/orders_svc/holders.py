"""Receivers whose bindings give them a known type that is not the type of
shop-lib's helper (spec 004 I-1): a dict, a list, a builtin call, a
module-level literal, the service's own class, a third-party client and a
name the service's own module builds. save_user is the one method of that
name among the imported modules, yet none of these calls is MainDb's: none
is linked. Also a parameter named like an imported function (I-4)."""

import requests

from shop_lib.db import MainDb, find_user_by_email  # noqa: F401

from .cache import InvoiceCache
from .deps import archive_db, invoice_cache

PENDING = {}


class PendingUsers:
    def __init__(self):
        self.by_id = {}
        self.queue = []
        self.counts = dict()
        self.cache = InvoiceCache()
        self.http = requests.Session()
        self.db = MainDb(None)

    def save_pending(self, user):
        self.by_id.save_user(user)  # expect: none
        self.queue.save_user(user)  # expect: none
        self.counts.save_user(user)  # expect: none
        self.cache.save_user(user)  # expect: none
        self.http.save_user(user)  # expect: none
        PENDING.save_user(user)  # expect: none
        invoice_cache.save_user(user)  # expect: none

    # A field built by shop-lib's own constructor is pinned to that type (way 3).
    def save(self, user):
        self.db.save_user(user)  # expect: write inferred main users repo=shop-lib via=MainDb.save_user hops=1


# deps builds archive_db with shop-lib's ArchiveDb, which defines no
# save_user: the call names that type (counted in the overview only), never
# MainDb's method.
def save_archived(user):
    archive_db.save_user(user)  # expect: unresolved 0


# A parameter named like the imported function shadows it (I-4).
def lookup_with(find_user_by_email, email):
    return find_user_by_email(email)  # expect: none
