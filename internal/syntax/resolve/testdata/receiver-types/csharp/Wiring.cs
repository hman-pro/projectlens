using Lib.Repos;

namespace Stores.Wiring;

// FR-008: another project's interface the project implements keeps today's
// edge (research R5: an outside type named in a project type's base list).
public class SqlRepo : IRepo
{
    public void Save(string u) { }
}

public class Wire
{
    public void OutsideBase(IRepo repo, string u)
    {
        repo.Save(u); // edge: SqlRepo#Save(string).
    }
}
