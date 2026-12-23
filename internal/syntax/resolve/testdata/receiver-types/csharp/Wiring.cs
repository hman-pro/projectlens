using Lib.Repos;

namespace Stores.Wiring;

// Another project's interface the project implements: the index run cannot
// say which types implement it, so there is no edge (spec 012 FR-004).
public class SqlRepo : IRepo
{
    public void Save(string u) { }
}

public class Wire
{
    public void OutsideBase(IRepo repo, string u)
    {
        repo.Save(u); // no-edge: SqlRepo#Save(string).
    }
}
