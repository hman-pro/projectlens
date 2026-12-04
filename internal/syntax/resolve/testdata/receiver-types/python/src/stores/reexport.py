from stores import UserStore


# Spec 005 R4: a class imported through its package's re-export is the
# project's class; touch comes from its base (AuditLog.touch is a lookalike).
def through_package(u):
    s = UserStore()
    s.touch(u)  # edge: BaseStore#touch().


def through_package_annotation(s: UserStore, u):
    s.touch(u)  # edge: BaseStore#touch().
