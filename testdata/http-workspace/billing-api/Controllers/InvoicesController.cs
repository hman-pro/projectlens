using Microsoft.AspNetCore.Mvc;

namespace Billing.Controllers;

[ApiController]
[Route("api/invoices")]
public class InvoicesController : ControllerBase
{
    [HttpGet("{id}")]
    public IActionResult Get(int id)
    {
        return Ok(new { id });
    }

    [HttpPost]
    public IActionResult Create([FromBody] object invoice)
    {
        return Created("api/invoices/1", invoice);
    }
}
