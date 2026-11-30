"""A local cache that reuses the catalog's names; excluded by the declaration."""

from shop_lib.catalog import Containers
from shop_lib.db import MainDb


class LocalCache:
    def __init__(self):
        self.store = {}
        self.db = MainDb(None)

    def get(self, key):
        bucket = self.store.setdefault(Containers.users, {})  # expect: none
        return bucket.get(key)

    def warm(self):
        return self.db.query(Containers.users, "SELECT * FROM c")  # expect: none

    def default_bucket(self):
        name = Containers.users  # expect: none
        return name
