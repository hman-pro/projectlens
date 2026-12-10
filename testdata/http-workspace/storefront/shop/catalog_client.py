import requests


def get_catalog_json(path):
    return requests.get("http://catalog-api:8080" + path).json()


def fetch_catalog(path):
    return get_catalog_json(path)


def show_item(item_id):
    return requests.get(f"http://catalog-api:8080/items/{item_id}").json()


def show_reviews(item_id):
    return requests.get(f"http://catalog-api:8080/items/{item_id}/reviews").json()


def show_stats():
    return requests.get("http://catalog-api:8080/admin/stats").json()


def show_featured():
    return fetch_catalog("/items/7")


# Disabled: requests.get(f"{CATALOG}/items/{item_id}")
