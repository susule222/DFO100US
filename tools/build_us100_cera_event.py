"""Build the visible US100 cash-shop Activity manifest from local PVF exports."""
import argparse
import gzip
import json
from pathlib import Path
import re


def build(audit, catalog, output):
    shop = audit / "shop"
    shop_meta = json.loads((shop / "exports.json").read_bytes())[0]
    assert shop_meta["entry"]["archive_path"] == "etc/(r)cerashop.etc"
    cells = json.loads((shop / "00-(r)cerashop.etc.tokens.json").read_bytes())
    start = next(i for i, t in enumerate(cells) if t.get("text") == "[item event]" and t["type"] == 3)
    stop = next(i for i, t in enumerate(cells) if t.get("text") == "[/item event]" and t["type"] == 3)
    chunk = cells[start + 1:stop]
    assert len(chunk) % 14 == 0
    products = []
    for i in range(0, len(chunk), 14):
        r = chunk[i:i+14]
        assert [t["type"] for t in r] == [0]*8 + [6, 0, 0, 0, 6, 0]
        if r[9]["value"] in (0, 1):
            p, tid, q, gold = (r[k]["value"] for k in range(4))
            assert p > 0 and tid > 0 and q > 0 and gold > 0 and all(r[k]["value"] == 0 for k in range(4, 8))
            products.append([p, tid, q, gold])
    assert len(products) == 18 and len({q[0] for q in products}) == 18
    data = json.loads(gzip.decompress(catalog.read_bytes()))
    pvf_source = json.loads((shop / "archive.json").read_bytes())["checksum"]
    assert data["source"]["checksum"] == pvf_source
    assert json.loads((audit / "stacks/archive.json").read_bytes())["checksum"] == pvf_source
    assert json.loads((audit / "contracts/archive.json").read_bytes())["checksum"] == pvf_source
    original = json.loads((output.parent / "cerashop_us100.json").read_bytes())
    prices = {r[0]: r for r in original["rows"]}
    for pid, tid, qty, gold in products:
        assert prices[pid] == [pid, tid, qty, 0, gold, 0]
    boxes, known = {}, set()
    todo = [str(q[1]) for q in products]
    while todo:
        key = todo.pop()
        if key in known:
            continue
        known.add(key)
        if key not in data["boxes"]:
            continue
        box = boxes[key] = data["boxes"][key]
        for group in box.get("g", []) + list(box.get("c", {}).values()):
            for item in group:
                if item.get("k", "s") != "a":
                    assert item.get("k", "s") == "s"
                    todo.append(str(item["t"]))
    stacks = audit / "stacks"
    paths = json.loads((audit / "stackpaths.json").read_bytes())
    manifest = {r["entry"]["archive_path"]: r for r in json.loads((stacks / "exports.json").read_bytes())}
    metadata = {}
    for k in sorted(known, key=int):
        p, = paths[k]
        export = manifest[p]
        cells = json.loads((stacks / export["text_file"].replace(".txt", ".tokens.json")).read_bytes())
        tags = {t["text"]: cells[i+1] for i, t in enumerate(cells[:-1]) if t["type"] == 3}
        typ = tags["[stackable type]"]
        assert typ["type"] == 6 and typ["text"]
        limit = tags.get("[stack limit]", {"type": 0, "value": 0})
        assert limit["type"] == 0 and limit["value"] >= 0
        metadata[k] = {"type": typ["text"], "limit": limit["value"]}
    contracts = {}
    premium = next((audit / "contracts").glob("*.txt")).read_text(encoding="utf-8")
    for key, expected in {50002533: [118, 3], 10151653: [73, 15], 590004690: [125, 15]}.items():
        match, = list(re.finditer(r"\[item\]\s+"+str(key)+r"\s+\[term\]\s+(\d+)", premium))
        parsed = [int(re.findall(r"\[type\]\s+(\d+)", premium[:match.start()])[-1]), int(match[1])]
        assert parsed == expected and str(key) in known
        contracts[str(key)] = parsed
    assert len(boxes) == 22 and len(metadata) == 169, (len(boxes), len(metadata))
    result = dict(source=original["source"], pvf_source=pvf_source, shop_sha256=shop_meta["raw_sha256"],
                  products=products, boxes=boxes, stacks=metadata, contracts=contracts)
    output.write_text(json.dumps(result, ensure_ascii=False, sort_keys=True, separators=(",", ":"))+"\n", encoding="utf-8")


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("audit", type=Path)
    p.add_argument("catalog", type=Path)
    p.add_argument("output", type=Path)
    a = p.parse_args()
    build(a.audit, a.catalog, a.output)
