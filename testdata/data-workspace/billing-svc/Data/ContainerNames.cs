using System.Collections.Generic;

namespace Billing.Data;

// Container names of the shared document database (a declared catalog).
public static class ContainerNames
{
    public const string Users = "users";
    public const string Invoices = "invoices";

    // The catalog's own definitions contribute nothing.
    public static readonly IReadOnlyDictionary<string, string> PartitionKeys =
        new Dictionary<string, string> { [Users] = "/id", [Invoices] = "/customerId" }; // expect: none

    public static string KeyFor(string name) => PartitionKeys.GetValueOrDefault(Users, name); // expect: none
}

// Code beside the catalog in its own file contributes nothing either.
public static class ContainerKeys
{
    public static void RegisterAll() =>
        Keys.Register(ContainerNames.Users, "/id"); // expect: none
}

public static class Keys
{
    public static void Register(string container, string key) { }
}
