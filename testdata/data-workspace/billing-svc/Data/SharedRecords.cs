using System;
using System.Threading.Tasks;
using Microsoft.Azure.Cosmos;

namespace Billing.Data;

// A declared access class on the main database: containers(name) returns a container.
public class SharedRecords
{
    private readonly Func<string, Container> containers;

    public SharedRecords(Func<string, Container> containers)
    {
        this.containers = containers;
    }

    public FeedIterator<T> QueryAsync<T>(string container, string sql) =>
        containers(container).GetItemQueryIterator<T>(sql); // expect: none

    public Task SaveUserAsync(object user) =>
        containers(ContainerNames.Users).UpsertItemAsync(user); // expect: write extracted main users

    public Task DeleteInvoiceAsync(string id) =>
        this.containers(ContainerNames.Invoices).DeleteItemAsync<object>(id, new PartitionKey(id)); // expect: write extracted main invoices
}
