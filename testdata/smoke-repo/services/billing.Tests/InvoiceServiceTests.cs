using System.Collections.Generic;
using Xunit;

namespace Acme.Billing.Tests;

public class InvoiceServiceTests
{
    [Fact]
    public void ChargeAddsTax()
    {
        var service = new InvoiceService(new MemRepo(), new Ledger(), new List<object>());

        var total = service.Charge(new Invoice("inv-1", "acme", 100m));

        Assert.Equal(120m, total);
    }
}
