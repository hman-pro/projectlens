"""Send notifications and keep an outbox.

``save`` and ``build_rows`` share their names with functions in the reports
project on purpose: calls must never resolve across projects.
"""

import json
from pathlib import Path


def build_rows(messages):
    return [{"to": to, "body": body} for to, body in messages]


def save(rows, outbox):
    Path(outbox).write_text(json.dumps(rows), encoding="utf-8")
    return len(rows)


def send(messages, outbox):
    return save(build_rows(messages), outbox)
