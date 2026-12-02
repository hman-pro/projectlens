using System;
using System.Threading.Tasks;
using Microsoft.Azure.Cosmos;

namespace Records.Data;

// A declared access class on the main database: containers(name) returns a container.
public class RecordsDb
{
    private readonly Func<string, Container> containers;

    public RecordsDb(Func<string, Container> containers)
    {
        this.containers = containers;
    }

    public Task<ItemResponse<object>> Fetch(string container, string id) =>
        containers(container).ReadItemAsync<object>(id, new PartitionKey(id)); // expect: none

    public Task Put(string container, object item) =>
        containers(container).UpsertItemAsync(item); // expect: none
}
