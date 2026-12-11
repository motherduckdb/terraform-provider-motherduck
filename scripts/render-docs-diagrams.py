#!/usr/bin/env python3
# /// script
# requires-python = ">=3.10"
# dependencies = ["resvg-py==0.5.0"]
# ///
"""Run with uv run scripts/render-docs-diagrams.py, then make docs.

Each diagram has one SVG source. Rasterize that source at 2x for Registry
Markdown. Set DIAGRAM_FONT_DIR to a directory of local OTF or TTF files.
"""

import os
from html import escape
from pathlib import Path
from xml.etree import ElementTree

import resvg_py


HERE = Path(__file__).resolve().parent
OUT = HERE.parent / "templates" / "assets"
INK = "#383838"
MUTED = "#595854"
SAND = "#F4EFEA"
SKY = "#CDE9FF"
GARDEN = "#CBEFE7"
WHITE = "#FFFFFF"
PURPLE = "#674399"
ACCESS = "#175F87"
BODY = "Inter, Arial, DejaVu Sans, sans-serif"
MONO = "Aeonik Mono, Menlo, DejaVu Sans Mono, monospace"
WIDTH = 1000


class Diagram:
    def __init__(self, title, description, height, legend):
        self.height = height
        self.parts = [
            f'<svg xmlns="http://www.w3.org/2000/svg" width="{WIDTH}" height="{height}" '
            f'viewBox="0 0 {WIDTH} {height}" role="img" aria-labelledby="title description">',
            f'<title id="title">{escape(title)}</title>',
            f'<desc id="description">{escape(description)}</desc>',
            f'<rect width="100%" height="100%" fill="{SAND}"/>',
        ]
        self.asset(OUT / "motherduck-mark.svg", 31, 23, 36)
        self.text(80, 52, title, 30, bold=True)
        self.path(f"M32 {height-63} H968", "#CDC6BF", 1.5)
        for x, color, label in legend:
            self.link(x, x+48, height-31, "", color)
            self.text(x+60, height-25, label, 17, color=MUTED)

    def asset(self, path, x, y, width):
        # Keep the complete brand illustration and its aspect ratio.
        source = path.read_text().strip()
        scale = width / float(ElementTree.fromstring(source).attrib["width"])
        self.parts.append(f'<g transform="translate({x} {y}) scale({scale})">{source}</g>')

    def text(self, x, y, value, size=19, *, bold=False, mono=False, color=INK, center=False):
        family = MONO if mono else BODY
        self.parts.append(
            f'<text x="{x}" y="{y}" text-anchor="{"middle" if center else "start"}" '
            f'font-family="{family}" font-size="{size}" font-weight="{700 if bold or mono else 400}" '
            f'fill="{color}">{escape(value)}</text>'
        )

    def path(self, data, color=INK, width=2.5, fill="none"):
        dash = ' stroke-dasharray="7 7"' if color == PURPLE and fill == "none" else ""
        self.parts.append(f'<path d="{data}" stroke="{color}" stroke-width="{width}" '
                          f'stroke-linejoin="round" stroke-linecap="round" fill="{fill}"{dash}/>')

    def card(self, x, y, w, h, fill=WHITE):
        for offset, color in [(4, INK), (0, fill)]:
            self.parts.append(f'<rect x="{x+offset}" y="{y+offset}" width="{w}" height="{h}" '
                              f'rx="14" fill="{color}" stroke="{INK}" stroke-width="2"/>')

    def node(self, x, y, w, title, detail, fill=WHITE):
        self.card(x, y, w, 91, fill)
        self.text(x+w/2, y+37, title, 22, bold=True, center=True)
        self.text(x+w/2, y+67, detail, 18, center=True)

    def link(self, x1, x2, y, verb, color=INK):
        dx = 1 if x2 > x1 else -1
        self.path(f"M{x1} {y} H{x2-8*dx}", color)
        self.path(f"M{x2} {y} l{-10*dx} -6 v12 Z", color, 1, color)
        if verb:
            self.text((x1+x2)/2, y-13, verb, 16, bold=True, color=color, center=True)

    def down(self, x, y1, y2, verb, color=INK):
        self.path(f"M{x} {y1} V{y2-9}", color)
        self.path(f"M{x} {y2} l-6 -10 h12 Z", color, 1, color)
        self.text(x+13, (y1+y2)/2+5, verb, 16, bold=True, color=color)

    def label(self, x, y, label):
        self.text(x, y, label, 17, mono=True, color=MUTED)

    def save(self, name):
        svg = "\n".join([*self.parts, "</svg>", ""])
        ElementTree.fromstring(svg)
        fonts = os.environ.get("DIAGRAM_FONT_DIR")
        png = resvg_py.svg_to_bytes(svg_string=svg, zoom=2, font_dirs=[fonts] if fonts else [])
        (OUT / f"{name}.svg").write_text(svg)
        (OUT / f"{name}.png").write_bytes(png)


PROVISION = (32, PURPLE, "Terraform provisioning")
FLOW = (331, INK, "Data flow")
READ = (560, ACCESS, "Read access")


def overview():
    d = Diagram("From Terraform to a shared warehouse",
                "Terraform provisions a writer database and a reader account. A pipeline loads "
                "the database. The reader attaches a restricted share and queries it on its own compute.",
                439, [PROVISION, FLOW, READ])
    d.asset(HERE / "assets" / "coding-duck.svg", 731, 13, 264)
    d.card(32, 90, 650, 78)
    d.text(55, 121, "Terraform", 22, bold=True)
    d.text(55, 149, "Define accounts, compute, databases and share grants.")
    d.down(155, 175, 234, "creates", PURPLE)
    d.path("M554 175 V194 H847", PURPLE)
    d.down(847, 194, 234, "creates", PURPLE)
    d.node(32, 244, 246, "Writer account", "Owns the database", GARDEN)
    d.node(372, 244, 256, "Restricted share", "Publishes selected data")
    d.node(722, 244, 242, "Reader account", "Uses its own compute", SKY)
    d.link(289, 364, 290, "shares")
    d.link(713, 639, 290, "reads", ACCESS)
    d.text(34, 364, "A pipeline loads the writer’s tables.", 17, color=MUTED)
    d.text(568, 364, "Attach once, then query from BI or an app.", 17, color=MUTED)
    d.save("readme-architecture")


def deployment():
    d = Diagram("Which account runs each step?",
                "An admin creates accounts. A writer creates the warehouse. A pipeline loads it. "
                "The reader attaches the share with a setup token before using a read-scaling token.",
                584, [PROVISION, FLOW, READ])
    rows = [
        ("01", "Admin root", "Admin token", "creates", PURPLE, "Service accounts", "Writer, reader, tokens and compute"),
        ("02", "Writer root", "Writer SQL token", "defines", PURPLE, "Warehouse and access", "Database, schemas, share and grants"),
        ("03", "Pipeline", "Writer SQL token", "loads", INK, "Tables in the warehouse", "Check row counts and freshness"),
        ("04", "BI or application", "Reader token", "queries", ACCESS, "Attached share", "Attach once with read-write access"),
    ]
    for i, (n, actor, token, verb, color, dest, detail) in enumerate(rows):
        y = 81 + i*110
        d.text(32, y+55, n, 28, mono=True, color=MUTED)
        d.node(98, y, 284, actor, token, (WHITE, GARDEN, GARDEN, SKY)[i])
        d.link(395, 521, y+47, verb, color)
        d.node(531, y, 433, dest, detail)
    d.save("deployment-model")


def warehouse():
    d = Diagram("How a revised order reaches the mart",
                "The writer owns all three layers. The latest revision of each order feeds a daily "
                "aggregate. BI with the writer’s read-scaling token can read every layer.",
                527, [(32, INK, "Data flow"), (230, ACCESS, "Read access")])
    d.label(32, 102, "ONE WRITER ACCOUNT   /   THREE DATABASES")
    for x, layer, name, kind, color in [
        (32, "RAW", "orders", "All revisions", WHITE),
        (377, "TRANSFORM", "orders_latest", "Latest per order", GARDEN),
        (722, "MARTS", "daily_revenue", "Completed orders", SKY),
    ]:
        d.card(x, 129, 242, 125, color)
        d.label(x+19, 160, layer)
        d.text(x+19, 199, name, 23, bold=True)
        d.text(x+19, 231, kind, 18)
        d.path(f"M{x+121} 268 V291", ACCESS)
    d.link(286, 368, 195, "filters")
    d.link(631, 713, 195, "sums")
    d.path("M153 291 H843 M498 291 V333", ACCESS)
    for x in (153, 498, 843):
        d.path(f"M{x} 266 l-6 10 h12 Z", ACCESS, 1, ACCESS)
    d.text(513, 319, "queries", 16, bold=True, color=ACCESS)
    d.node(295, 341, 406, "Writer’s read pool", "BI can query all three databases", SKY)
    d.save("layered-warehouse")


def customers():
    d = Diagram("Route each tenant to its own reader",
                "The backend authenticates the tenant and selects a reader. Acme and Globex "
                "have separate read pools and restricted shares. One writer owns both databases.",
                471, [(32, ACCESS, "Read access")])
    d.label(32, 106, "APPLICATION")
    d.label(392, 106, "READER ACCOUNTS")
    d.label(732, 106, "ONE WRITER")
    d.node(32, 211, 239, "Backend", "Authenticate tenant")
    for y, tenant, count in [(139, "Acme", "42 events"), (287, "Globex", "17 events")]:
        d.node(391, y, 229, tenant+" reader", "Read pool", SKY)
        d.node(731, y, 233, tenant+" share", count+" in sample", GARDEN)
        d.path(f"M283 257 H301 V{y+46}", ACCESS)
        d.link(301, 382, y+46, "routes", ACCESS)
        d.link(632, 722, y+46, "queries", ACCESS)
    d.save("customer-facing-analytics")


def readers():
    d = Diagram("One share, three independent readers",
                "Dashboards, notebooks and an AI agent each query the same restricted share "
                "through a separate service account with a read-scaling token and its own read pool.",
                539, [(32, ACCESS, "Read access")])
    d.label(32, 104, "CONSUMER")
    d.label(381, 104, "SERVICE ACCOUNT")
    d.label(733, 104, "WRITER")
    for i, (tool, purpose, account) in enumerate([
        ("Dashboards", "Scheduled refresh", "BI reader"),
        ("Notebooks", "Interactive SQL", "Analyst reader"),
        ("AI agent", "Tool calls", "Agent reader"),
    ]):
        y = 129+i*119
        d.node(32, y, 230, tool, purpose)
        d.link(273, 371, y+46, "uses", ACCESS)
        d.node(381, y, 232, account, "Own read pool", SKY)
        d.link(625, 722, y+46, "queries", ACCESS)
    d.card(732, 129, 232, 329, GARDEN)
    d.path("M826 225 V210 a22 22 0 0 1 44 0 V225")
    d.path("M813 225 h70 v48 h-70 Z", fill=WHITE)
    d.path("M848 245 v10", width=6)
    d.text(848, 323, "Restricted share", 23, bold=True, center=True)
    d.text(848, 358, "Curated marts", 19, center=True)
    d.save("bi-and-agent-readers")


def lake():
    d = Diagram("Where DuckLake stores your data",
                "Terraform sets up a DuckLake catalog and scoped storage secret in MotherDuck. "
                "The writer uses that secret to write data files to a prefix in your S3 bucket.",
                460, [PROVISION, FLOW])
    d.node(32, 92, 250, "Terraform", "Writer SQL token")
    d.node(32, 259, 250, "Pipeline", "Loads page views")
    d.card(408, 92, 272, 258, GARDEN)
    d.label(431, 128, "MOTHERDUCK")
    d.text(431, 173, "DuckLake catalog", 23, bold=True)
    d.text(431, 203, "Schemas and tables")
    d.path("M431 222 H657", "#6BB5A6", 1.5)
    d.text(431, 266, "Storage secret", 23, bold=True)
    d.text(431, 296, "Scoped to the prefix")
    d.link(295, 398, 141, "configures", PURPLE)
    d.link(295, 398, 305, "inserts")
    d.card(796, 132, 168, 180, SKY)
    d.label(819, 169, "YOUR S3")
    for y in (190, 206, 222):
        d.path(f"M820 {y} h120 v10 h-120 Z", INK, 1.5, WHITE)
    d.text(880, 273, "Data files", 22, bold=True, center=True)
    d.link(692, 785, 222, "writes")
    d.save("data-lake")


def promotion():
    d = Diagram("Promote the same code to production",
                "A pull request deploys a preview and main deploys staging. A published release "
                "deploys the exact tag to a separate production account. Each account is provisioned first.",
                484, [PROVISION, (331, INK, "Code deployment")])
    d.node(32, 92, 250, "Pull request", "Branch preview")
    d.node(372, 92, 250, "Merge to main", "Staging deployment")
    d.node(714, 92, 250, "Publish release", "Exact release tag")
    d.down(157, 196, 253, "deploys")
    d.down(497, 196, 253, "deploys")
    d.down(839, 196, 253, "deploys")
    d.node(32, 263, 590, "Staging account", "Close the pull request to remove its preview", GARDEN)
    d.node(714, 263, 250, "Production", "Separate account", SKY)
    d.path("M283 389 H839", PURPLE)
    d.text(32, 395, "Terraform creates both", 20, bold=True, color=PURPLE)
    for x in (327, 839):
        d.path(f"M{x} 389 V377", PURPLE)
        d.path(f"M{x} 366 l-6 10 h12 Z", PURPLE, 1, PURPLE)
    d.save("blueprints-promotion")


if __name__ == "__main__":
    for diagram in (overview, deployment, warehouse, customers, readers, lake, promotion):
        diagram()
