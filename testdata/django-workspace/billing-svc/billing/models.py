from django.db import models


class Invoice(models.Model):
    amount = models.IntegerField()


class Task(models.Model):
    class Meta:
        db_table = "tasks"
