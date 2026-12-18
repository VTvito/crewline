"""One-off seed extractor: pulls the richest example array for each staffing
entity out of the OpenAPI specs in ../../openapi and writes them as JSON seed
files next to this script.

Run once (the JSON output is committed); not used at runtime by staffing-api.

    python staffing-api/seed/_extract.py
"""
import json
import os
import yaml

HERE = os.path.dirname(os.path.abspath(__file__))
OPENAPI = os.path.normpath(os.path.join(HERE, "..", "..", "openapi"))

# (spec file, key holding the entity array, output file)
JOBS = [
    ("consultants.yaml", "consultants", "consultants.json"),
    ("engagements.yaml", "engagements", "engagements.json"),
    ("training-catalog.yaml", "courses", "courses.json"),
    ("staffing-requests.yaml", "staffing_requests", "staffing_requests.json"),
    ("staffing-requests.yaml", "proposals", "proposals.json"),
]


def find_longest_array(node, key):
    """Walk the whole parsed YAML and return the longest list found under `key`
    in any mapping (so we grab the richest example regardless of nesting)."""
    best = []
    if isinstance(node, dict):
        v = node.get(key)
        if isinstance(v, list) and len(v) > len(best):
            best = v
        for child in node.values():
            cand = find_longest_array(child, key)
            if len(cand) > len(best):
                best = cand
    elif isinstance(node, list):
        for child in node:
            cand = find_longest_array(child, key)
            if len(cand) > len(best):
                best = cand
    return best


def main():
    for spec, key, out in JOBS:
        with open(os.path.join(OPENAPI, spec), "r", encoding="utf-8") as f:
            doc = yaml.safe_load(f)
        arr = find_longest_array(doc, key)
        dest = os.path.join(HERE, out)
        # newline="\n" keeps the output byte-identical on every platform.
        with open(dest, "w", encoding="utf-8", newline="\n") as f:
            json.dump(arr, f, ensure_ascii=False, indent=2)
        print(f"{out}: {len(arr)} records  <- {spec}::{key}")


if __name__ == "__main__":
    main()
