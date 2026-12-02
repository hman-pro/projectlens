"""shop-lib's public names: re-exports of its submodules (spec 004 way 4)."""

from .api import find_user_by_email
from .db import MainDb

# A shared instance consumers import by name (spec 004 T026 I-1): an object,
# neither a module nor a type.
default_db = MainDb(None)
