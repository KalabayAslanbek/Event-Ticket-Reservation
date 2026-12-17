"""Statistics and charts of one experiment.

Reads the JSON summary of every measured run and the per-request CSV files
written by the load generator, and writes into <experiment>/analysis/:

  runs.csv        one row per run (the JSON summaries)
  summary.csv     per scenario and strategy: median, min and max of five runs
  tables.tex      LaTeX tables for the thesis
  *.pdf, *.png    charts (PDF for the thesis, PNG for a quick look)

Usage: python analysis/analyze.py results/<experiment>
"""

import glob
import json
import os
import sys

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt  # noqa: E402
import pandas as pd  # noqa: E402

STRATEGIES = ["pessimistic", "optimistic", "repeatable-read", "serializable", "atomic"]
LABELS = {
    "pessimistic": "Pessimistic",
    "optimistic": "Optimistic",
    "repeatable-read": "Repeatable Read",
    "serializable": "Serializable",
    "atomic": "Atomic update",
}
# Fixed colour and marker per strategy in every chart; the markers keep the
# strategies apart in grayscale print and for colour-blind readers.
COLORS = dict(zip(STRATEGIES, ["#2a78d6", "#eb6834", "#1baf7a", "#eda100", "#e87ba4"]))
MARKERS = dict(zip(STRATEGIES, ["o", "s", "^", "D", "v"]))

GA_SERIES = ["ga-250", "ga-500", "ga-1000", "ga-2000"]
MAIN_SCENARIOS = ["ga-1000", "seat-hot", "seat-spread"]

METRICS = [
    "success", "soldOut", "gaveUp", "errors", "attemptsMean", "attemptsMax",
    "latencyP50Us", "latencyP95Us", "latencyP99Us", "latencyMaxUs",
    "durationUs", "throughput", "newConnections",
]

plt.rcParams.update({
    "font.size": 9,
    "axes.edgecolor": "#888888",
    "axes.linewidth": 0.6,
    "axes.spines.top": False,
    "axes.spines.right": False,
    "axes.grid": True,
    "grid.color": "#e4e4e4",
    "grid.linewidth": 0.6,
    "axes.axisbelow": True,
    "xtick.color": "#555555",
    "ytick.color": "#555555",
    "legend.frameon": False,
    "pdf.fonttype": 42,
})


def load_runs(exp_dir):
    files = sorted(glob.glob(os.path.join(exp_dir, "*.json")))
    if not files:
        sys.exit(f"no run summaries in {exp_dir}")
    runs = pd.DataFrame([json.load(open(f, encoding="utf-8")) for f in files])
    bad = runs[~runs["verifyOk"]]
    if len(bad):
        # A run that broke an invariant indicates a defect and is not compared.
        print(f"warning: {len(bad)} runs failed verify and are left out: {list(bad['runId'])}")
        runs = runs[runs["verifyOk"]]
    runs["strategy"] = pd.Categorical(runs["strategy"], STRATEGIES, ordered=True)
    return runs.drop(columns=["violations"])


def summarize(runs):
    """Median, min and max over the repetitions of every configuration."""
    g = runs.groupby(["scenario", "strategy"], observed=True)[METRICS]
    s = g.agg(["median", "min", "max"])
    s.columns = [f"{m}_{a}" for m, a in s.columns]
    s["runs"] = g.size()
    return s.reset_index()


def save(fig, out_dir, name):
    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, name + ".pdf"))
    fig.savefig(os.path.join(out_dir, name + ".png"), dpi=200)
    plt.close(fig)


def ga_series_chart(summary, out_dir, metric, ylabel, name, scale=1.0):
    """Median of a metric against the number of buyers, with min-max bars."""
    s = summary[summary["scenario"].isin(GA_SERIES)].copy()
    s["buyers"] = s["scenario"].str.removeprefix("ga-").astype(int)
    fig, ax = plt.subplots(figsize=(5.8, 3.2))
    for st in STRATEGIES:
        d = s[s["strategy"] == st].sort_values("buyers")
        med = d[f"{metric}_median"] * scale
        err = [med - d[f"{metric}_min"] * scale, d[f"{metric}_max"] * scale - med]
        ax.errorbar(d["buyers"], med, yerr=err, label=LABELS[st], color=COLORS[st],
                    marker=MARKERS[st], markersize=5, linewidth=1.5, capsize=3, elinewidth=0.8)
    ax.set_xscale("log", base=2)
    ax.set_xticks([250, 500, 1000, 2000], ["250", "500", "1000", "2000"])
    ax.minorticks_off()
    ax.set_xlabel("Buyers (general admission, capacity 100)")
    ax.set_ylabel(ylabel)
    ax.set_ylim(bottom=0)
    ax.legend(fontsize=8)
    save(fig, out_dir, name)


def scenarios_chart(summary, out_dir):
    """Median response time p50 and p99 per strategy in the main scenarios."""
    fig, axes = plt.subplots(2, len(MAIN_SCENARIOS), figsize=(5.8, 4.2), sharex=True)
    for row, (metric, title) in enumerate([("latencyP50", "p50"), ("latencyP99", "p99")]):
        for col, sc in enumerate(MAIN_SCENARIOS):
            ax = axes[row][col]
            d = summary[summary["scenario"] == sc].set_index("strategy").reindex(STRATEGIES)
            med = d[f"{metric}Us_median"] / 1000
            err = [med - d[f"{metric}Us_min"] / 1000, d[f"{metric}Us_max"] / 1000 - med]
            x = range(len(STRATEGIES))
            ax.bar(x, med, width=0.8, color=[COLORS[s] for s in STRATEGIES],
                   edgecolor="white", linewidth=1)
            ax.errorbar(x, med, yerr=err, fmt="none", ecolor="#333333", elinewidth=0.8, capsize=2)
            ax.grid(axis="x", visible=False)
            ax.set_ylim(bottom=0)
            if row == 0:
                ax.set_title(sc, fontsize=9)
            if col == 0:
                ax.set_ylabel(f"Response time {title} [ms]")
            ax.set_xticks(list(x), [LABELS[s] for s in STRATEGIES], rotation=45, ha="right", fontsize=7.5)
    save(fig, out_dir, "scenarios-response-time")


def ecdf_chart(exp_dir, out_dir, scenario):
    """Distribution of response times of all requests of a scenario (five runs pooled)."""
    fig, ax = plt.subplots(figsize=(5.8, 3.2))
    for st in STRATEGIES:
        files = sorted(glob.glob(os.path.join(exp_dir, f"{scenario}-{st}-r*.csv")))
        lat = pd.concat([pd.read_csv(f, usecols=["latency_us"]) for f in files])["latency_us"] / 1000
        lat = lat.sort_values().reset_index(drop=True)
        ax.step(lat, (lat.index + 1) / len(lat), where="post", color=COLORS[st],
                linewidth=1.5, label=LABELS[st])
    ax.set_xlabel(f"Response time [ms] ({scenario}, all requests of five runs)")
    ax.set_ylabel("Share of requests")
    ax.set_xlim(left=0)
    ax.set_ylim(0, 1.01)
    ax.legend(fontsize=8, loc="lower right")
    save(fig, out_dir, f"ecdf-{scenario}")


def fmt_int(v):
    return f"{v:,.0f}".replace(",", "\\,")


def tables(summary, out_dir):
    lines = []
    lines.append("% Generated by analysis/analyze.py; medians of five runs.")
    lines.append(r"\begin{tabular}{l r r r r r r r}")
    lines.append(r"\toprule")
    lines.append(r"Strategy & \texttt{SUCCESS} & \texttt{SOLD\_OUT} & \texttt{GAVE\_UP} & Attempts & p50 [ms] & p99 [ms] & Throughput [req/s] \\")
    for sc in MAIN_SCENARIOS + [s for s in GA_SERIES if s not in MAIN_SCENARIOS]:
        d = summary[summary["scenario"] == sc].set_index("strategy").reindex(STRATEGIES)
        lines.append(r"\midrule")
        lines.append(rf"\multicolumn{{8}}{{l}}{{\emph{{\texttt{{{sc}}}}}}} \\")
        for st in STRATEGIES:
            r = d.loc[st]
            lines.append(
                f"{LABELS[st]} & {fmt_int(r['success_median'])} & {fmt_int(r['soldOut_median'])} & "
                f"{fmt_int(r['gaveUp_median'])} & {r['attemptsMean_median']:.2f} & "
                f"{r['latencyP50Us_median'] / 1000:.1f} & {r['latencyP99Us_median'] / 1000:.1f} & "
                f"{fmt_int(r['throughput_median'])} \\\\"
            )
    lines.append(r"\bottomrule")
    lines.append(r"\end{tabular}")
    with open(os.path.join(out_dir, "tables.tex"), "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    exp_dir = sys.argv[1]
    out_dir = os.path.join(exp_dir, "analysis")
    os.makedirs(out_dir, exist_ok=True)

    runs = load_runs(exp_dir)
    runs.to_csv(os.path.join(out_dir, "runs.csv"), index=False)
    summary = summarize(runs)
    summary.to_csv(os.path.join(out_dir, "summary.csv"), index=False)
    if (runs["newConnections"] > 0).any():
        print("warning: some requests opened a connection inside the measured time:")
        print(runs[runs["newConnections"] > 0][["runId", "newConnections"]].to_string(index=False))

    ga_series_chart(summary, out_dir, "latencyP50Us", "Response time p50 [ms]", "ga-response-time", 1 / 1000)
    ga_series_chart(summary, out_dir, "throughput", "Throughput [requests/s]", "ga-throughput")
    ga_series_chart(summary, out_dir, "attemptsMean", "Mean attempts per request", "ga-attempts")
    scenarios_chart(summary, out_dir)
    for sc in MAIN_SCENARIOS:
        ecdf_chart(exp_dir, out_dir, sc)
    tables(summary, out_dir)
    print(f"{len(runs)} runs, {len(summary)} configurations, results in {out_dir}")


if __name__ == "__main__":
    main()
