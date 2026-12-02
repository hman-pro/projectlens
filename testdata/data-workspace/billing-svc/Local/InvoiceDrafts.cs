namespace Billing.Local;

// A billing method named like records-lib's InvoiceLedger.FindInvoice (spec
// 004 T026 b): a call qualified by InvoiceLedger never counts it as a
// candidate. It touches no container.
public class InvoiceDrafts
{
    public object FindInvoice(string id) => id;
}
