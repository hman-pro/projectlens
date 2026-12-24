from django.contrib.auth.models import User

from shop.db import AuditDb
from shop.models import Archive, Customer, Job, Order

ALL_ORDERS = Order.objects.all()


def open_orders():
    return Order.objects.filter(total__gt=0)


def close_orders():
    Order.objects.filter(total=0).delete()


def add_order():
    order = Order(total=1)
    order.save()


def replace_order():
    order = Order(total=2)
    order.save()
    Order.objects.create(total=2)


def customers():
    return Customer.objects.all()


def reset(flag):
    row = Order(total=0)
    if flag:
        row = Customer(name="")
    row.save()


def pending_jobs():
    return Job.objects.all()


def users():
    return User.objects.all()


def archived():
    return Archive.objects.all()


def audit_trail():
    db = AuditDb()
    return db.query("order_audit")


def summary():
    return open_orders(), audit_trail()
