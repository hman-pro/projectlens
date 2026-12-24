from shop.models import Order


def legacy_orders():
    return Order.objects.all()
