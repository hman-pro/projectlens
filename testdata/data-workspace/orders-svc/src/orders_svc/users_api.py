"""Order service code that reads the shared users container."""

from shop_lib.catalog import Containers
from shop_lib.db import MainDb


def get_user(user_id):
    db = MainDb(None)
    return db.query(Containers.users, user_id)  # expect: read extracted main users


def read_user(user_id):
    db = MainDb(None)
    container = db.containers[Containers.users]
    return container.read_item(user_id, user_id)  # expect: read extracted main users


def search_users(db, sql):
    # db is a parameter: query is declared on two classes of two databases.
    return db.query(Containers.users, sql)  # expect: read ambiguous main users; read ambiguous archive users


def log_invoice_container(logger):
    logger.info(Containers.invoices)  # expect: reference ambiguous main invoices; reference ambiguous archive invoices


def get_user_by_value(user_id):
    # A plain Enum catalog member passed through `.value`: the member itself.
    db = MainDb(None)
    return db.query(Containers.users.value, user_id)  # expect: read extracted main users
