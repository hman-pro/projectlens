"""Container names of the shared document database (a declared catalog)."""

from enum import StrEnum


class Containers(StrEnum):
    users = "users"
    invoices = "invoices"
    groups = "groups"

    @classmethod
    def all(cls):
        return list(cls)  # expect: none


# The catalog's own definitions (partition keys) contribute nothing.
PARTITION_KEYS = {
    Containers.users: "/id",  # expect: none
    Containers.invoices: "/customer_id",  # expect: none
    Containers.groups: "/id",  # expect: none
}


def register_keys(container, key):
    PARTITION_KEYS[container] = key


# Module-level code beside the catalog is part of its own definitions.
register_keys(Containers.users, "/id")  # expect: none
