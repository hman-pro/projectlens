import requests



def report_or_archive(final):
    if final:
        path = "/api/archive/1"
    else:
        path = "/api/reports/1"
    return requests.get("http://billing-api:5000" + path).json()


class ReportClient:
    def __init__(self):
        self.report_path = "/api/reports/2"

    def switch_to_archive(self):
        self.report_path = "/api/archive/2"

    def fetch(self):
        return requests.get("http://billing-api:5000" + self.report_path).json()


class Section:
    def __init__(self, path):
        self.path = path

    def load(self):
        return requests.get("http://billing-api:5000" + self.path).json()


def reports_section():
    return Section("/api/reports/3")


def archive_section():
    return Section("/api/archive/3")


def section_path(kind, section_id):
    return f"/api/{kind}/{section_id}"


def fetch_section(kind):
    return requests.get("http://billing-api:5000" + section_path(kind, 4)).json()


def reports_page():
    return fetch_section("reports")


def archive_page():
    return fetch_section("archive")


def get_json(path):
    return requests.get("http://billing-api:5000" + path).json()


def load_section(path):
    return get_json(path)


def load_reports():
    return load_section("/api/reports/5")


def load_archive():
    return load_section("/api/archive/5")
