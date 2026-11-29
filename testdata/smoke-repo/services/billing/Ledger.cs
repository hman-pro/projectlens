using System.Collections.Generic;
using System.Linq;

namespace Acme.Billing;

public partial class Ledger
{
    private readonly List<(string InvoiceId, decimal Amount)> _entries = new();

    public decimal Balance() => _entries.Sum(e => e.Amount);
}
