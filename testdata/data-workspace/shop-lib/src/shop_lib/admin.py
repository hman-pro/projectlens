"""Back-office helpers outside any access class."""

from shop_lib.catalog import Containers, register_keys
from shop_lib.db import MainDb


def read_user_raw(client, user_id):
    # A literal container name in a direct SDK call: the database is unknown.
    return client.get_container_client("users").read_item(user_id, user_id)  # expect: read ambiguous main users; read ambiguous archive users


def audit_names():
    return [str(c) for c in sorted(Containers)]  # expect: none


def reset_group_keys():
    # A catalog member passed to an undeclared function: a reference.
    register_keys(Containers.groups, "/id")  # expect: reference ambiguous main groups; reference ambiguous archive groups


def checked(container):
    # A helper receiving the container as a parameter: nothing is attributed.
    return container.read_all_items()  # expect: none


# Module-level code: attributed to the file.
seed_db = MainDb(None)
seed_db.upsert({"id": "seed"}, Containers.users)  # expect: write extracted main users


def cache_merge(cache, value):
    # A literal given to a declared method name on an unrelated object: nothing.
    cache.merge("session-key", value)  # expect: none
