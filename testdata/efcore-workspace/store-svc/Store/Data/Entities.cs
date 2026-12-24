namespace Store.Data;

public class Order
{
    public int Id { get; set; }
    public string Status { get; set; }
    public int CustomerId { get; set; }

    public void Cancel()
    {
        Status = "cancelled";
    }
}

public class Customer
{
    public int Id { get; set; }
    public string Name { get; set; }
}

public class Coupon
{
    public int Id { get; set; }
}
