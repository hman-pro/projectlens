from django.db import models


def archive_name():
    return "shop_archive"


class Order(models.Model):
    total = models.IntegerField()

    class Meta:
        db_table = "shop_orders"


class Customer(models.Model):
    name = models.TextField()


class Job(models.Model):
    class Meta:
        db_table = "tasks"


class Tag(models.Model):
    label = models.TextField()


class Archive(models.Model):
    class Meta:
        db_table = archive_name()
