import requests


class Gateway:
    def __init__(self, base_url):
        self.url = base_url

    def ping(self):
        return requests.get(self.url + "/bulk").json()


def refund_status(gateway_url):
    return requests.get(gateway_url + "/orders/bulk/refunds").json()


def lookup(kind):
    url = route_for(kind)
    return requests.get(url + "/bulk").json()


def item_reviews(gateway_url, key):
    return requests.get(gateway_url + "/items/" + key + "/reviews").json()


def bulk_page(base):
    return requests.get(base + "/bulk").json()
