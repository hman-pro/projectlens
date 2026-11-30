"""Reports over the archive and a second store kind."""

from shop_lib import db as dbmod
from shop_lib.catalog import Containers as C


def archived_group_count():
    archive = dbmod.ArchiveDb(None)
    return archive.query(C.groups, "SELECT VALUE COUNT(1) FROM c")  # expect: read extracted archive groups


def find_order(docs, order_id):
    # docstore has no built-in defaults: find_one comes from the declaration.
    return docs.collection("orders").find_one({"_id": order_id})  # expect: read ambiguous - orders


def save_order(docs, order):
    orders = docs.collection("orders")
    orders.insert_one(order)  # expect: write ambiguous - orders
