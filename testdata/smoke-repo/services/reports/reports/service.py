"""Build and store sales and tax reports."""

from reports.util import save

__all__ = ["SalesReport", "make_report"]


class BaseReport:
    """Common layout for every report."""

    title = "Report"

    def __init__(self, rows):
        self.rows = rows

    def render(self):
        return self._format()

    def _format(self):
        lines = [self.title]
        lines.extend(f"{name}: {amount:.2f}" for name, amount in self.rows)
        return "\n".join(lines)


class SalesReport(BaseReport):
    title = "Sales"

    def total(self):
        return sum(amount for _, amount in self.rows)

    def summary(self):
        return self._format() + f"\nTotal: {self.total():.2f}"


class TaxReport(BaseReport):
    title = "Tax"

    def __init__(self, rows, rate=0.2):
        super().__init__(rows)
        self.rate = rate

    def tax_due(self):
        return round(sum(amount for _, amount in self.rows) * self.rate, 2)


def _private_helper(rows):
    return [row for row in rows if row[1] != 0]


def build_rows(data):
    return _private_helper(sorted(data.items()))


def make_report(kind, data, path):
    rows = build_rows(data)
    report = SalesReport(rows) if kind == "sales" else TaxReport(rows)
    save(report.render(), path)
    return report
