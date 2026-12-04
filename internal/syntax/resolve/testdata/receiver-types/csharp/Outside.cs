using System.Collections.Generic;
using Lib.Logging;
using Session = Lib.Orm.Session;

namespace Stores;

// Spec 005 US2: a call on a receiver typed outside the project (a library,
// builtin or collection type) has no edge to a lookalike project method.
public class Outside
{
    public void LibraryLogger(Logger log)
    {
        log.Info("x"); // no-edge: Formatter#Info(string).
    }

    public void BuiltinString()
    {
        string s;
        s.Trim(); // no-edge: Text#Trim().
    }

    public void Collection(List<User> users, User u)
    {
        users.Add(u); // no-edge: Users#Add(User).
    }

    public void AliasBound(Session s)
    {
        s.Query(); // no-edge: Session#Query().
    }
}
