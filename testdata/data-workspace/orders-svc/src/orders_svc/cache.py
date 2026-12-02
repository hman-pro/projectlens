"""An in-process invoice cache: its list_invoices touches no container."""


class InvoiceCache:
    def __init__(self):
        self.items = []

    def list_invoices(self):
        return list(self.items)
