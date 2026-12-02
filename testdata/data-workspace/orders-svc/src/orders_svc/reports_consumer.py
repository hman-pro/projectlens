"""Order service code calling a shop-lib report helper through a plain module's
re-export (shop_lib.reporting imported it from shop_lib.reports_db)."""

from shop_lib.reporting import group_report


def groups_report():
    return group_report()  # expect: read inferred main groups repo=shop-lib via=group_report hops=1
