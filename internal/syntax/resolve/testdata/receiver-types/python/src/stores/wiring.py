from lib.repos import IRepo


# Another project's interface the project implements: the index run cannot
# say which types implement it, so there is no edge (spec 012 FR-004).
class SqlRepo(IRepo):
    def save(self, u):
        pass


def outside_base(repo: IRepo, u):
    repo.save(u)  # no-edge: SqlRepo#save().
