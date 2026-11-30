"""Test code: the census skips it, so it contributes nothing."""

from shop_lib.catalog import Containers
from shop_lib.db import MainDb


def test_reads_users():
    db = MainDb(None)
    assert db.query(Containers.users, "SELECT * FROM c") is not None  # expect: none
