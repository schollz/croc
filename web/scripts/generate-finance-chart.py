# /// script
# requires-python = ">=3.11"
# dependencies = ["matplotlib>=3.9,<4", "pillow>=11,<14"]
# ///
"""Generate chart images from local invoices/chart-data.json: uv run scripts/generate-finance-chart.py."""
from decimal import Decimal
import io
import json
from pathlib import Path

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.ticker import FuncFormatter
from PIL import Image

PUBLIC = Path(__file__).resolve().parents[1] / "public" / "blog"
DATA = json.loads((PUBLIC.parents[2] / "invoices" / "chart-data.json").read_text())
SLUG = "what-it-costs-to-run-croc"
OUT = PUBLIC / "images"
PAPER, INK, MUTED, GRID = "#f7f5ee", "#202c2a", "#69716c", "#dedfd6"
GREEN, NAVY, RED = "#3b866e", "#263e54", "#b2513b"
ROWS = DATA["months"]
INCOME = [Decimal(str(r["donations"])) for r in ROWS]
COST = [Decimal(str(r["hosting"])) for r in ROWS]
NET = [a - b for a, b in zip(INCOME, COST)]
CUMULATIVE = [sum(NET[:i + 1]) for i in range(len(NET))]
SHORTFALLS = sum(n < 0 for n in NET)
assert len(ROWS) == 24 and SHORTFALLS == 16
assert sum(INCOME) == Decimal("2566.77")
assert sum(COST) == Decimal("2813.810")
assert sum(NET) == Decimal("-247.040")

plt.rcParams.update({
    "font.family": "DejaVu Sans", "font.size": 18, "text.color": INK,
    "axes.labelcolor": MUTED, "xtick.color": MUTED, "ytick.color": MUTED,
    "figure.facecolor": PAPER, "axes.facecolor": PAPER, "svg.fonttype": "path",
    "svg.hashsalt": SLUG, "axes.spines.top": False, "axes.spines.right": False,
    "axes.spines.left": False, "axes.spines.bottom": False,
})


def dollars(value, _position=None):
    return f"{'−' if value < 0 else ''}${abs(value):,.0f}"


def chart(mobile=False):
    fig = plt.figure(figsize=(7.2, 10.2) if mobile else (14.4, 9), dpi=100)
    left, right = (0.19, 0.95) if mobile else (0.12, 0.97)
    top = fig.add_axes([left, 0.57, right - left, 0.34])
    bottom = fig.add_axes([left, 0.10, right - left, 0.31])
    x = list(range(24))
    top.bar(x, [float(v) for v in INCOME], width=0.7, color=GREEN,
            label="Donations", zorder=3)
    top.plot(x, [float(v) for v in COST], color=NAVY, marker="s", markersize=5,
             linewidth=2.6, label="Hosting", zorder=4)
    top.set_ylim(0, 380)
    top.set_yticks([0, 100, 200, 300])
    top.set_ylabel("Monthly", fontsize=18, labelpad=16)
    top.yaxis.set_major_formatter(FuncFormatter(dollars))
    top.legend(loc="upper left", bbox_to_anchor=(0, 1.18), ncol=2,
               frameon=False, fontsize=17 if mobile else 18, handlelength=1.3,
               columnspacing=1.6, borderaxespad=0)
    bx = list(range(25))
    balance = [0.0] + [float(v) for v in CUMULATIVE]
    bottom.axhline(0, color=INK, linewidth=1.2)
    bottom.fill_between(bx, balance, 0, where=[v <= 0 for v in balance],
                        interpolate=True, color=RED, alpha=0.15)
    bottom.fill_between(bx, balance, 0, where=[v >= 0 for v in balance],
                        interpolate=True, color=GREEN, alpha=0.18)
    bottom.plot(bx, balance, color=INK, linewidth=2.7, zorder=3)
    bottom.scatter([24], [balance[-1]], color=RED, s=65, zorder=4)
    bottom.set_ylim(-360, 40)
    bottom.set_yticks([-300, -150, 0])
    bottom.yaxis.set_major_formatter(FuncFormatter(dollars))
    bottom.set_ylabel("Cumulative difference", fontsize=18, labelpad=16)
    bottom.annotate("−$247", xy=(24, balance[-1]),
                    xytext=(17 if mobile else 20, -320), fontsize=18, color=RED,
                    weight="bold", arrowprops=dict(arrowstyle="-", color=RED))
    for ax in (top, bottom):
        ax.grid(axis="y", color=GRID, linewidth=0.8, zorder=0)
        ax.tick_params(axis="both", length=0, pad=10, labelsize=16 if mobile else 18)
        ax.set_axisbelow(True)
    ticks = [0, 7, 14, 23] if mobile else [0, 4, 8, 12, 16, 20, 23]
    labels = ["Dec ’24", "Jul ’25", "Feb ’26", "Nov ’26"] if mobile else [
        "Dec ’24", "Apr ’25", "Aug ’25", "Dec ’25", "Apr ’26", "Aug ’26", "Nov ’26"]
    top.set_xlim(-0.7, 23.7)
    bottom.set_xlim(0, 24.5)
    top.set_xticks(ticks, labels)
    bottom.set_xticks([t + 1 for t in ticks], labels)
    name = f"{SLUG}-chart{'-mobile' if mobile else ''}"
    fig.savefig(OUT / f"{name}.svg", metadata={"Date": None, "Title": "Croc donations and hosting", "Description": "Monthly donations and hosting costs for 24 complete months. Donations fell short in 16 months, with a cumulative shortfall of $247.04."})
    if not mobile:
        fig.savefig(OUT / f"{name}.png", dpi=100, metadata={"Title": "Croc donations and hosting invoices"})
    plt.close(fig)


def cover():
    fig = plt.figure(figsize=(12, 6.3), dpi=100)
    for x, label, amount, color in [
        (0.075, "DONATIONS", sum(INCOME), GREEN),
        (0.43, "HOSTING", sum(COST), NAVY),
        (0.755, "SHORTFALL", -sum(NET), RED),
    ]:
        fig.text(x, 0.73, label, fontsize=15, color=MUTED)
        fig.text(x, 0.59, dollars(float(amount)), fontsize=40, weight="bold", color=color)
    ax = fig.add_axes([0.075, 0.33, 0.85, 0.11])
    total = float(sum(COST))
    offset = 0
    for value, color in [(float(sum(INCOME)), GREEN), (-float(sum(NET)), RED)]:
        ax.barh([0], [value], left=offset, height=1, color=color)
        offset += value
    ax.set_xlim(0, total)
    ax.set_ylim(-0.5, 0.5)
    ax.axis("off")
    buffer = io.BytesIO()
    fig.savefig(buffer, format="png", dpi=100)
    image = Image.open(buffer).convert("RGB")
    assert image.size == (1200, 630)
    image.save(OUT / f"{SLUG}.webp", quality=95)
    image.save(OUT / f"{SLUG}.jpg", quality=95, optimize=True)
    plt.close(fig)


if __name__ == "__main__":
    OUT.mkdir(parents=True, exist_ok=True)
    chart()
    chart(mobile=True)
    cover()
    print(f"Generated finance figures: {SHORTFALLS}/24 shortfall months; ${sum(NET):.2f} remainder.")
