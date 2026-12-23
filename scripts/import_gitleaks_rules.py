"""Convert the rules of a downloaded gitleaks release for internal/source.

usage: import_gitleaks_rules.py GITLEAKS_DIRECTORY VERSION

Only the rules are used, not the program. Its licence notice is copied beside them
and to docs/, which the release archive contains.
"""
import json
from pathlib import Path
import shutil
import sys
import tomllib

# internal/source finds literal values by the name they are assigned to, which
# leaves ordinary code alone more reliably than this rule does.
REPLACED = {"generic-api-key", "private-key"}


def allowances(section):
    """Every allowlist that looks at the text found, not at paths or commits."""
    found = []
    for entry in [section[k] for k in ("allowlist",) if k in section] + section.get("allowlists", []):
        kept = {"target": entry.get("regexTarget", "secret"), "regexes": entry.get("regexes", []),
                "stopwords": entry.get("stopwords", [])}
        if entry.get("condition") != "AND" and (kept["regexes"] or kept["stopwords"]):
            found.append(kept)
    return found


def main():
    source, version = Path(sys.argv[1]), sys.argv[2]
    config = tomllib.loads((source / "config/gitleaks.toml").read_text())
    rules = [{"id": r["id"], "regex": r["regex"], "keywords": r.get("keywords", []),
              "entropy": r.get("entropy", 0), "group": r.get("secretGroup", 0),
              "path": r.get("path", ""), "allow": allowances(r)}
             for r in config["rules"] if "regex" in r and r["id"] not in REPLACED]
    out = Path(__file__).resolve().parents[1] / "internal/source/rules"
    out.mkdir(parents=True, exist_ok=True)
    document = {"source": "https://github.com/gitleaks/gitleaks", "version": version,
                "allow": allowances(config), "rules": rules}
    (out / "gitleaks.json").write_text(json.dumps(document, indent=1, ensure_ascii=False) + "\n")
    shutil.copyfile(source / "LICENSE", out / "LICENSE.gitleaks")
    notice = "# gitleaks notice\n\nOperator masks secrets with the rules of gitleaks " + version + ", not with its program.\n\n"
    (out.parents[2] / "docs/GITLEAKS_NOTICES.md").write_text(notice + (source / "LICENSE").read_text())
    print(len(rules), "rules")


if __name__ == "__main__":
    main()
