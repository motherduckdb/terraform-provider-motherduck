#!/usr/bin/env python3
"""Build a Markdown map for agents from the generated provider reference."""

from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
DOCS = ROOT / "docs"
BASE = "https://raw.githubusercontent.com/motherduckdb/terraform-provider-motherduck/main"


def main():
    lines = [
        "# MotherDuck Terraform provider",
        "",
        "> Use the provider source motherduckdb/motherduck. This index follows main. Check the project's lock file and installed schema before choosing arguments.",
        "",
        "Use MOTHERDUCK_TOKEN for SQL ownership and MOTHERDUCK_ADMIN_TOKEN for REST administration. Keep state, plans, tokens and share URLs private.",
        "",
        "## Start here",
        "",
        f"- [Provider configuration]({BASE}/docs/index.md)",
        f"- [Plan with agents and CI]({BASE}/docs/guides/automation.md)",
        f"- [Runnable examples]({BASE}/examples/README.md)",
        f"- [Read-only connection check]({BASE}/examples/identity-check/README.md)",
    ]
    for directory, label in [
        ("resources", "Managed resources"),
        ("data-sources", "Data sources"),
        ("ephemeral-resources", "Ephemeral resources"),
        ("guides", "Guides"),
    ]:
        lines.extend(["", f"## {label}", ""])
        for path in sorted((DOCS / directory).glob("*.md")):
            if path == DOCS / "guides/automation.md":
                continue
            title = next((line[2:] for line in path.read_text().splitlines() if line.startswith("# ")), None)
            if not title:
                raise ValueError(f"{path} needs a top-level heading")
            lines.append(f"- [{title}]({BASE}/{path.relative_to(ROOT)})")
    (ROOT / "llms.txt").write_text("\n".join(lines) + "\n")


if __name__ == "__main__":
    main()
