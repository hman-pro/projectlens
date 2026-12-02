"""Objects the service shares at module level (spec 004 T026 a): consumers
import these names from here; none of them is a module."""

from shop_lib.db import ArchiveDb, MainDb

from .cache import InvoiceCache


def _connect():
    return MainDb(None)


main_db = _connect()

# Built by constructors here (I-1): a name imported from this module has
# the type it is built with, whatever the importing file imports.
archive_db = ArchiveDb(None)
invoice_cache = InvoiceCache()
