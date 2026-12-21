# Example outputs

> **Everything in this folder is SYNTHETIC.** The two CSV files are generated pseudo-random frame-time series in PresentMon 2.6.1 column format. They are **not measurements** and say nothing about how CS2 performs on any PC. They exist to show the analysis and comparison output. Real numbers come only from `cs2opt benchmark run` on your own system.

| File | What it shows |
|---|---|
| `SYNTHETIC-before.csv`, `SYNTHETIC-after.csv` | Generated input: ~60 s per run. "Before" has spikes and 30% DWM-composed frames; "after" has fewer spikes and independent flip only |
| `benchmark-before.txt`, `benchmark-after.txt` | `cs2opt benchmark import <csv> --label …` output |
| `benchmark-after.json` | `cs2opt benchmark show <id> --json`: the machine-readable session summary |
| `benchmark-compare.txt` | `cs2opt benchmark compare before after`: change, 95% range and verdict for 5 against 5 runs. Made from ten more generated captures (not included) |

Reproduce:

```powershell
cs2opt benchmark import docs\examples\SYNTHETIC-before.csv --label SYNTHETIC-before
cs2opt benchmark import docs\examples\SYNTHETIC-after.csv  --label SYNTHETIC-after
cs2opt benchmark list
cs2opt benchmark compare SYNTHETIC-before SYNTHETIC-after   # one run each: "too few runs to judge"
```

`scan`, `recommend` and `report` outputs are not included: they contain machine-specific data (hardware IDs, network addresses), so generate them on your own PC with `cs2opt report`.
