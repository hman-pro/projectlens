import logging
from typing import Optional

from lib import Session
from stores import types
from stores.types import AuditLog, Repo, UserStore

# Each function makes one call, so a call line names its caller.

# FR-001: an annotated module-level name.
shared: AuditLog = AuditLog()


def module_level(u):
    shared.save(u)  # edge: AuditLog#save().


def param(s: UserStore, u):
    s.save(u)  # edge: UserStore#save().
    s.save(u)  # no-edge: AuditLog#save().


def local_annotation(u):
    s: UserStore
    s = make()
    s.save(u)  # edge: UserStore#save().


def local_annotation_value(u):
    a: AuditLog = make()
    a.save(u)  # edge: AuditLog#save().


def make():
    pass


def constructor_local(u):
    x = UserStore()
    x.save(u)  # edge: UserStore#save().


# FR-003: type name forms.
def optional(s: Optional[UserStore], u):
    s.save(u)  # edge: UserStore#save().


def union_none(s: UserStore | None, u):
    s.save(u)  # edge: UserStore#save().


def forward_ref(s: "UserStore", u):
    s.save(u)  # edge: UserStore#save().


def generic(r: Repo[User], u):
    r.save(u)  # edge: Repo#save().


def qualified(a: types.AuditLog, u):
    a.save(u)  # edge: AuditLog#save().


# Inherited target: touch is defined on the base class for UserStore.
def inherited(s: UserStore, u):
    s.touch(u)  # edge: BaseStore#touch().
    s.touch(u)  # no-edge: AuditLog#touch().


class ClassBody:
    # FR-001: a class-body annotation.
    store: UserStore

    def use(self, u):
        self.store.save(u)  # edge: UserStore#save().


class Annotated:
    def __init__(self, make):
        # FR-001: self.x: T and self.x: T = v.
        self.plain: AuditLog
        self.valued: UserStore = make()

    def use_plain(self, u):
        self.plain.save(u)  # edge: AuditLog#save().

    def use_valued(self, u):
        self.valued.save(u)  # edge: UserStore#save().


class Assigned:
    def __init__(self, s: UserStore, a: Optional[AuditLog]):
        # FR-001: a field assigned an annotated parameter.
        self.s = s
        self.a = a

    def use_s(self, u):
        self.s.save(u)  # edge: UserStore#save().

    def use_a(self, u):
        self.a.save(u)  # edge: AuditLog#save().


# Spec 005 US2: a call on a receiver typed outside the project (a library,
# builtin or collection type) has no edge to a lookalike project method.
def library_logger(log: logging.Logger):
    log.info("x")  # no-edge: Formatter#info().


def builtin_list(users: list[User]):
    users.append(1)  # no-edge: Users#append().


def import_bound(s: Session):
    s.query()  # no-edge: Session#query().

