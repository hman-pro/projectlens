from typing import Generic, TypeVar

T = TypeVar("T")


class User:
    pass


class BaseStore:
    def touch(self, u):
        pass


# UserStore.save and AuditLog.save share a name: a match by name is ambiguous.
class UserStore(BaseStore):
    def save(self, u):
        pass


class AuditLog:
    def save(self, u):
        pass

    def touch(self, u):
        pass


class Repo(Generic[T]):
    def save(self, u):
        pass


# Lookalikes of library, builtin and collection methods (spec 005 US2).
class Formatter:
    def info(self, m):
        pass


class Users:
    def append(self, u):
        pass


class Session:
    def query(self):
        pass
