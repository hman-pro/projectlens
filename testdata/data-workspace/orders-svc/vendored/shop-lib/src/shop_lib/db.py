"""A vendored copy of part of shop-lib's access class; excluded by path."""

from shop_lib.catalog import Containers


class MainDb:
    def __init__(self, client):
        self.containers = {}

    def query(self, container, sql):
        return self.containers[container].query_items(sql)  # expect: none

    def find_user(self, user_id):
        return self.query(Containers.users, user_id)  # expect: none
