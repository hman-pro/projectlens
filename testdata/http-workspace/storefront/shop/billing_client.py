import requests

from shop.settings import BILLING_BASE_URL, SHIPPING_BASE_URL


def get_json(path):
    return requests.get("http://billing-api:5000" + path).json()


def show_invoice():
    return get_json("/api/invoices/42")


def invoice_from_config(invoice_id):
    return requests.get(f"{BILLING_BASE_URL}/api/invoices/{invoice_id}").json()


def shipment_status(shipment_id):
    return requests.get(f"{SHIPPING_BASE_URL}/shipments/{shipment_id}").json()


def billing_health():
    return requests.get("http://billing-api:5000/health").json()


def exchange_rate():
    return requests.get("https://api.example.com/rates/usd").json()
