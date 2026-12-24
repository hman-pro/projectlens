from billing.models import Invoice, Task
from shop.orders import audit_trail, open_orders


def bill_open_orders():
    audit_trail()
    return open_orders()


def record_invoice():
    Invoice.objects.update_or_create(amount=1)


def queued():
    return Task.objects.count()
