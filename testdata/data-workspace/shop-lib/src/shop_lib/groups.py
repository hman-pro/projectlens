"""Two group stores over two databases: their methods share one name."""

from shop_lib.catalog import Containers
from shop_lib.db import ArchiveDb, MainDb


class GroupStore:
    def group_count(self):
        db = MainDb(None)
        return db.query(Containers.groups, "SELECT VALUE COUNT(1) FROM c")  # expect: read extracted main groups


class ArchivedGroupStore:
    def group_count(self):
        archive = ArchiveDb(None)
        return archive.query(Containers.groups, "SELECT VALUE COUNT(1) FROM c")  # expect: read extracted archive groups


# A shared instance (T026 I-1): consumers import it by name.
default_groups = GroupStore()
