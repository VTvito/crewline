"""One-off seed extractor: pulls the richest example array for each HR entity
out of the OpenAPI specs in ../../openapi and writes them as JSON seed files
next to this script.

Run once (the JSON output is committed); not used at runtime by hr-api.

    python hr-api/seed/_extract.py
"""
import json
import os
import yaml

HERE = os.path.dirname(os.path.abspath(__file__))
OPENAPI = os.path.normpath(os.path.join(HERE, "..", "..", "openapi"))

# (spec file, key holding the entity array, output file)
JOBS = [
    ("hr-employees.yaml", "dipendenti", "employees.json"),
    ("tender-planning.yaml", "tenders", "tenders.json"),
    ("training-catalog.yaml", "corsi", "courses.json"),
    ("job-positions.yaml", "job_positions", "job_positions.json"),
    ("job-positions.yaml", "candidature", "candidatures.json"),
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
        with open(dest, "w", encoding="utf-8") as f:
            json.dump(arr, f, ensure_ascii=False, indent=2)
        print(f"{out}: {len(arr)} records  <- {spec}::{key}")


if __name__ == "__main__":
    main()
