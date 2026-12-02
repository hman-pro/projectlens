using Records.Data;
using Records.Users;

namespace Records.Invoices;

// An instance store over invoices that counts like UserStore.
public class InvoiceArchive : IRecordCounter
{
    public object CountAll()
    {
        var records = new RecordsDb(null);
        return records.Fetch("invoices", "count"); // expect: read extracted main invoices
    }
}
