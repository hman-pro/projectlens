namespace Acme.Billing
{
    /// <summary>Stores and loads invoices.</summary>
    public interface IRepo
    {
        Invoice? Find(string id);

        void Save(Invoice invoice);
    }
}
