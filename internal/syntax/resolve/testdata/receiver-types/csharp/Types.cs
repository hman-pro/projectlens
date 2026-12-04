namespace Stores;

public class User { }

public class BaseStore
{
    public void Touch(string u) { }
}

// UserStore.Save and AuditLog.Save share a name: a match by name is ambiguous.
public class UserStore : BaseStore
{
    public void Save(string u) { }
}

public class AuditLog
{
    public void Save(string u) { }
    public void Touch(string u) { }
}

public class Repo<T>
{
    public void Save(string u) { }
}

public class Other
{
    public void Save(string u) { }
}

public static class Holder
{
    public static AuditLog Shared = new AuditLog();
}

// Lookalikes of library, builtin and collection methods (spec 005 US2).
public class Formatter
{
    public void Info(string m) { }
}

public class Text
{
    public void Trim() { }
}

public class Users
{
    public void Add(User u) { }
}
