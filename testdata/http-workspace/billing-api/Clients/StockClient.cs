using System.Net.Http;
using System.Threading.Tasks;

namespace Billing.Clients;

public class StockClient
{
    private readonly HttpClient _http = new HttpClient();
    private string _path;

    public StockClient()
    {
        _path = "/items/1";
    }

    public void UseArchive()
    {
        _path = "/archive/1";
    }

    public Task<string> Fetch()
    {
        return _http.GetStringAsync("http://catalog-api:8080" + _path);
    }

    private string PathFor(string kind, int id)
    {
        return $"/{kind}/{id}";
    }

    public Task<string> FetchItem()
    {
        return _http.GetStringAsync("http://catalog-api:8080" + PathFor("items", 2));
    }

    public Task<string> FetchArchived()
    {
        return _http.GetStringAsync("http://catalog-api:8080" + PathFor("archive", 2));
    }
}
