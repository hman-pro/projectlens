"""Report helpers that import the catalog and the access class through modules
that only imported them (spec 004 research R3, in-project re-exports): they are
the declared catalog and class, as if imported directly."""

from shop_lib import MainDb
from shop_lib.api import Containers as AllContainers
from shop_lib.db import Containers


# Containers through shop_lib.db (a plain module that imported it from
# shop_lib.catalog), MainDb through the package's re-export of shop_lib.db.
def group_report():
    db = MainDb(None)
    return db.query(Containers.groups, "SELECT * FROM c")  # expect: read extracted main groups


# Containers through a wildcard (shop_lib.api -> shop_lib.db -> shop_lib.catalog).
def save_group_report(report):
    db = MainDb(None)
    db.upsert(report, AllContainers.groups)  # expect: write extracted main groups
