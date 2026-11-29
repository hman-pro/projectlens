namespace Acme.Billing;

public class RefundPolicy
{
    public bool IsRefundable(Invoice invoice) => invoice.Amount > 0;
}

// Deliberate syntax error: the indexer must keep RefundPolicy and skip the rest.
public class HalfWritten
{
    public void Oops(Invoice invoice
    {
        if (invoice.Amount > {
    }
