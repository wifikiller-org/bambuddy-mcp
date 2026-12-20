#!/usr/bin/env python3
"""Extract pinned OrcaSlicer preset membership without building the slicer."""

import hashlib
import json
import pathlib
import re
import sys

REVISION = "74449c731fb5ebcbb13dd950aa2016feef83a76c"
SOURCES = {
    "src/libslic3r/Preset.cpp": "4de7b4aacd90882670541c12e2f28f3de05bf203a18272f13cefaef9d9e681c1",
    "src/libslic3r/PresetBundle.cpp": "a5f597a51e256b0da1fcc898e845ef6c9fd54edc084126cb5e3914c81b6888f0",
    "src/libslic3r/PrintConfig.cpp": "d24db8d744e567bf1156d432acbbea7b2ad178d6b6b350eecf8707c1ce3fab54",
}
LISTS = (
    ("src/libslic3r/Preset.cpp", "s_Preset_print_options", "process"),
    ("src/libslic3r/Preset.cpp", "s_Preset_filament_options", "filament"),
    ("src/libslic3r/Preset.cpp", "s_Preset_printer_options", "machine"),
    ("src/libslic3r/Preset.cpp", "s_Preset_machine_limits_options", "machine"),
    ("src/libslic3r/PrintConfig.cpp", "m_extruder_option_keys", "machine"),
    ("src/libslic3r/PresetBundle.cpp", "s_project_options", "project"),
)


def extract(text, name):
    match = re.search(r"\b" + re.escape(name) + r"\s*(?:=\s*)?\{([^{}]*)\}", text, re.S)
    if not match:
        raise ValueError(f"missing literal option list {name}")
    body = re.sub(r"/\*.*?\*/|//[^\n]*", "", match.group(1), flags=re.S)
    values = re.findall(r'"([A-Za-z0-9_]+)"', body)
    remaining = re.sub(r'"[A-Za-z0-9_]+"', "", body)
    if remaining.strip(" \t\r\n,") or not values or len(set(values)) != len(values):
        raise ValueError(f"unsupported or duplicate option list {name}")
    return values


def generate(root):
    texts = {}
    for path, digest in SOURCES.items():
        data = (root / path).read_bytes()
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(f"source digest mismatch: {path}")
        texts[path] = data.decode("utf-8")
    options = {}
    for path, name, owner in LISTS:
        for key in extract(texts[path], name):
            entry = options.setdefault(key, {"owners": [], "sources": []})
            if owner not in entry["owners"]:
                entry["owners"].append(owner)
            entry["sources"].append(f"{path}:{name}")
    for entry in options.values():
        entry["owners"].sort()
        entry["sources"].sort()
    return {
        "format_version": 1,
        "slicer": "OrcaSlicer",
        "slicer_version": "2.5.4",
        "upstream": "https://github.com/SoftFever/OrcaSlicer",
        "revision": REVISION,
        "source_sha256": SOURCES,
        "options": options,
    }


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: generate-orca-ownership.py <pinned-source-root>")
    try:
        print(json.dumps(generate(pathlib.Path(sys.argv[1])), sort_keys=True, separators=(",", ":")))
    except (OSError, UnicodeError, ValueError) as error:
        raise SystemExit(str(error))
