"""One-off data migrations; excluded by module."""

from shop_lib.catalog import Containers
from shop_lib.db import MainDb


def backfill():
    db = MainDb(None)
    db.upsert({"id": "backfill"}, Containers.users)  # expect: none
