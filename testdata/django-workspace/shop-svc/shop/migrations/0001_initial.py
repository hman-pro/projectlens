from shop.models import Order


def backfill():
    Order.objects.update(total=0)
