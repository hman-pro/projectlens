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
