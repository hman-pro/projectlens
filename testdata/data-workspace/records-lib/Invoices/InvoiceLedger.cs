using Records.Data;

namespace Records.Invoices;

// Static helpers over the declared access class.
public static class InvoiceLedger
{
    public static object FindInvoice(string id)
    {
        var records = new RecordsDb(null);
        return records.Fetch("invoices", id); // expect: read extracted main invoices
    }

    public static void ArchiveInvoice(object invoice)
    {
        var records = new RecordsDb(null);
        records.Put("invoices", invoice); // expect: write extracted main invoices
    }
}
