namespace Stores;

public class User { }

public interface IRepo
{
    void Save(string u);
}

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
