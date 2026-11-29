from reports.service import SalesReport, build_rows, make_report


def test_build_rows_drops_zero_amounts():
    assert build_rows({"b": 2.0, "a": 0}) == [("b", 2.0)]


def test_make_report_writes_file(tmp_path):
    report = make_report("sales", {"widgets": 10.0}, tmp_path / "sales.txt")
    assert isinstance(report, SalesReport)
    assert (tmp_path / "sales.txt").read_text().startswith("Sales")
