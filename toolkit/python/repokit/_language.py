"""Filename metadata generated from pinned CodeGraph, without loading a parser."""

import json
import posixpath
from importlib.resources import files

_CATALOG: dict[str, str] = json.loads(
    files("repokit").joinpath("languages.json").read_text(encoding="utf-8")
)


def language(path: str) -> str:
    base = posixpath.basename(path)
    ext = ("." + base.rsplit(".", 1)[1]).lower() if "." in base else ""
    return _CATALOG.get(ext, "")
