using System;

namespace Acme.Billing;

public abstract class ServiceBase
{
    protected const decimal TaxRate = 0.2m;

    protected ServiceBase(string name)
    {
        Name = name;
    }

    public string Name { get; }

    protected decimal ComputeTax(decimal amount) => Math.Round(amount * TaxRate, 2);
}
