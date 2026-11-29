"""File helpers for the reports service."""

from pathlib import Path


def save(text, path):
    Path(path).write_text(text, encoding="utf-8")
    return path


def charge(amount, rate=0.2):
    return round(amount * (1 + rate), 2)
