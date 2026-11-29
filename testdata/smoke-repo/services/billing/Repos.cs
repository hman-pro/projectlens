using System.Collections.Generic;

namespace Acme.Billing
{
    public class SqlRepo : IRepo
    {
        private readonly string _connectionString;

        public SqlRepo(string connectionString)
        {
            _connectionString = connectionString;
        }

        public Invoice? Find(string id)
        {
            // SELECT id, customer, amount FROM invoices WHERE id = @id
            return null;
        }

        public void Save(Invoice invoice)
        {
            // INSERT INTO invoices (id, customer, amount) VALUES (@id, @customer, @amount)
        }
    }

    public class MemRepo : IRepo
    {
        private readonly Dictionary<string, Invoice> _items = new();

        public Invoice? Find(string id) => _items.TryGetValue(id, out var invoice) ? invoice : null;

        public void Save(Invoice invoice) => _items[invoice.Id] = invoice;
    }
}
