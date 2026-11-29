using System.Collections.Generic;

namespace Acme.Billing;

/// <summary>Charges invoices, posts them to the ledger and publishes them.</summary>
public class InvoiceService : ServiceBase
{
    private readonly IRepo _repo;
    private readonly Ledger _ledger;
    private readonly List<object> _notifiers;

    public InvoiceService(IRepo repo, Ledger ledger, List<object> notifiers)
        : base("invoices")
    {
        _repo = repo;
        _ledger = ledger;
        _notifiers = notifiers;
    }

    public decimal Charge(Invoice invoice) => Charge(invoice, ComputeTax(invoice.Amount));

    public decimal Charge(Invoice invoice, decimal tax)
    {
        var total = invoice.Amount + tax;
        _ledger.Post(invoice, total);
        _repo.Save(invoice);
        return total;
    }

    public string Publish(Invoice invoice, string format)
    {
        // The view and notifier types are only known at run time, so a
        // syntax-only indexer cannot narrow Render or Notify to one class.
        dynamic view = PickView(format);
        string body = view.Render(invoice);
        foreach (dynamic notifier in _notifiers)
        {
            notifier.Notify(invoice.Customer, body);
        }
        return body;
    }

    private static object PickView(string format) =>
        format == "pdf" ? new InvoicePdfView() : new InvoiceHtmlView();
}
