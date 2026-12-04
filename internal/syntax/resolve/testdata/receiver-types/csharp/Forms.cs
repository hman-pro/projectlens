using System;

namespace Stores;

// Each method makes one call, so a call line names its caller.
public class Forms
{
    // FR-002: parameters.
    public void MethodParam(UserStore s, string u)
    {
        s.Save(u); // edge: UserStore#Save(string).
        s.Save(u); // no-edge: AuditLog#Save(string).
    }

    public Forms(UserStore s, AuditLog a)
    {
        s.Save("x"); // edge: UserStore#Save(string).
    }

    public void LambdaParam(string u)
    {
        Action<AuditLog> act = (AuditLog a) => a.Save(u); // edge: AuditLog#Save(string).
        act(null);
    }

    // FR-002: typed locals.
    public void TypedLocalInit(string u)
    {
        UserStore s = Make();
        s.Save(u); // edge: UserStore#Save(string).
    }

    public void TypedLocalNoInit(string u)
    {
        AuditLog a;
        a = null;
        a.Save(u); // edge: AuditLog#Save(string).
    }

    private UserStore Make() => null;

    // Constructor-built locals.
    public void NewLocal(string u)
    {
        var x = new UserStore();
        x.Save(u); // edge: UserStore#Save(string).
    }

    public void NewTypedLocal(string u)
    {
        AuditLog x = new();
        x.Save(u); // edge: AuditLog#Save(string).
    }

    // FR-002: fields and properties, with and without initializer.
    private UserStore _plain;
    private AuditLog _init = new AuditLog();
    public UserStore PlainProp { get; set; }
    public AuditLog InitProp { get; set; } = new AuditLog();

    public void FieldBare(string u)
    {
        _plain.Save(u); // edge: UserStore#Save(string).
    }

    public void FieldThis(string u)
    {
        this._plain.Save(u); // edge: UserStore#Save(string).
    }

    public void FieldInitBare(string u)
    {
        _init.Save(u); // edge: AuditLog#Save(string).
    }

    public void FieldInitThis(string u)
    {
        this._init.Save(u); // edge: AuditLog#Save(string).
    }

    public void PropBare(string u)
    {
        PlainProp.Save(u); // edge: UserStore#Save(string).
    }

    public void PropThis(string u)
    {
        this.PlainProp.Save(u); // edge: UserStore#Save(string).
    }

    public void PropInitBare(string u)
    {
        InitProp.Save(u); // edge: AuditLog#Save(string).
    }

    public void PropInitThis(string u)
    {
        this.InitProp.Save(u); // edge: AuditLog#Save(string).
    }

    // FR-003: type name forms.
    private Repo<User> _generic;
    private UserStore? _nullable;
    private Stores.AuditLog _qualified;

    public void Generic(string u)
    {
        _generic.Save(u); // edge: Repo`1#Save(string).
    }

    public void Nullable(string u)
    {
        _nullable.Save(u); // edge: UserStore#Save(string).
    }

    public void Qualified(string u)
    {
        _qualified.Save(u); // edge: AuditLog#Save(string).
    }

    public void NullableParam(UserStore? s, string u)
    {
        s.Save(u); // edge: UserStore#Save(string).
    }

    // Inherited target: Touch exists on the base class only for UserStore.
    public void Inherited(UserStore s, string u)
    {
        s.Touch(u); // edge: BaseStore#Touch(string).
        s.Touch(u); // no-edge: AuditLog#Touch(string).
    }
}

// FR-002: a field or property assigned a parameter takes its type.
public class Assigned
{
    private UserStore _field;
    public AuditLog Prop { get; set; }

    public Assigned(UserStore s, AuditLog a)
    {
        _field = s;
        Prop = a;
    }

    public void ViaField(string u)
    {
        _field.Save(u); // edge: UserStore#Save(string).
    }

    public void ViaProp(string u)
    {
        Prop.Save(u); // edge: AuditLog#Save(string).
    }
}

// FR-002: primary constructor parameters are visible in every member.
public class Primary(UserStore store, AuditLog log)
{
    public void UseStore(string u)
    {
        store.Save(u); // edge: UserStore#Save(string).
    }

    public void UseLog(string u)
    {
        log.Save(u); // edge: AuditLog#Save(string).
    }
}
