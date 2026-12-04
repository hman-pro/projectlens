from lib.repos import IRepo


# FR-008: a library interface the project implements keeps today's edge
# (research R5: an outside type named in a project type's base list).
class SqlRepo(IRepo):
    def save(self, u):
        pass


def outside_base(repo: IRepo, u):
    repo.save(u)  # edge: SqlRepo#save().
