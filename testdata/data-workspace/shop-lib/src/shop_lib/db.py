"""Data-access classes: one instance per database (declared access classes)."""

from shop_lib.catalog import Containers


class ArchiveDb:
    """Reaches the archive database."""

    def __init__(self, client):
        self.client = client
        self.containers = {}

    def query(self, container, sql):
        return self.containers[container].query_items(sql)  # expect: none

    def count_groups(self):
        return len(list(self.containers[Containers.groups].read_all_items()))  # expect: read extracted archive groups


class MainDb:
    """Reaches the main database; holds an ArchiveDb as self.archive."""

    def __init__(self, client):
        self.client = client
        self.containers = {}
        self.archive = ArchiveDb(client)

    # Declared access methods. The container arrives as a parameter here,
    # so their bodies record nothing.
    def query(self, container, sql):
        return self.containers[container].query_items(sql)  # expect: none

    def upsert(self, item, container):
        return self.containers[container].upsert_item(item)  # expect: none

    def merge(self, container, item):
        current = self.containers[container].read_item(item["id"], item["id"])  # expect: none
        current.update(item)
        return self.containers[container].replace_item(item["id"], current)  # expect: none

    def partition_key(self, container):
        return "/id"

    # Helpers that name their container.
    def find_user(self, user_id):
        return self.query(Containers.users, user_id)  # expect: read extracted main users

    def load_profile(self, user_id):
        return self.find_user(user_id)  # expect: read inferred main users

    def load_account(self, user_id):
        return self.load_profile(user_id)  # expect: read inferred main users

    def load_summary(self, user_id):
        return self.load_account(user_id)  # expect: read inferred main users

    def load_report(self, user_id):
        return self.load_summary(user_id)  # expect: none

    def save_user(self, user):
        self.upsert(user, Containers.users)  # expect: write extracted main users

    def merge_user(self, user):
        self.merge(Containers.users, user)  # expect: readwrite extracted main users

    def user_partition(self):
        return self.partition_key(Containers.users)  # expect: none

    def list_invoices(self):
        return list(self.containers[Containers.invoices].read_all_items())  # expect: read extracted main invoices

    def list_groups(self):
        return self.query(Containers.groups, "SELECT * FROM c")  # expect: read extracted main groups

    def list_archived_groups(self):
        return self.archive.query(Containers.groups, "SELECT * FROM c")  # expect: read extracted archive groups

    def describe(self, name):
        return self.client.describe(Containers.invoices, name)  # expect: reference extracted main invoices


# A module-level helper (not a declared access method): consumers in other
# repositories call it by import, by module qualifier and through re-exports.
def find_user_by_email(email):
    db = MainDb(None)
    return db.query(Containers.users, email)  # expect: read extracted main users
