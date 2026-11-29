namespace Acme.Billing;

public partial class Ledger
{
    public decimal Post(Invoice invoice, decimal amount)
    {
        _entries.Add((invoice.Id, amount));
        return Balance();
    }
}
