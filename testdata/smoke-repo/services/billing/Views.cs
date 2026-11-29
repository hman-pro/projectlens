namespace Acme.Billing;

public class InvoicePdfView
{
    public string Render(Invoice invoice) => $"%PDF invoice {invoice.Id} for {invoice.Customer}";
}

public class InvoiceHtmlView
{
    public string Render(Invoice invoice) => $"<h1>Invoice {invoice.Id}</h1><p>{invoice.Customer}</p>";
}
