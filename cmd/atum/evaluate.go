package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lord1Egypt/atum/internal/research"
)

// evaluateCmd runs the train/validation/held-out comparison on a candle CSV
// file and prints a summary; --out writes the full JSON report.
func evaluateCmd(args []string) error {
	fs := flag.NewFlagSet("evaluate", flag.ContinueOnError)
	csvPath := fs.String("csv", "", "candle CSV: timestamp,open,high,low,close[,volume]")
	symbol := fs.String("symbol", "", "symbol label for the report")
	timeframe := fs.String("timeframe", "1h", "timeframe label for the report")
	strategies := fs.String("strategies", "", "comma-separated built-in strategies (default: all)")
	capital := fs.Float64("capital", 10000, "fictional starting capital per window")
	out := fs.String("out", "", "write the full JSON report to this file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *csvPath == "" || *symbol == "" {
		return fmt.Errorf("usage: atum evaluate --csv FILE --symbol SYMBOL [--timeframe 1h] [--strategies a,b] [--out report.json]")
	}
	f, err := os.Open(*csvPath)
	if err != nil {
		return err
	}
	candles, err := research.LoadCandlesCSV(f)
	f.Close()
	if err != nil {
		return err
	}
	var names []string
	if *strategies != "" {
		names = strings.Split(*strategies, ",")
	}
	strats, err := research.Strategies(names)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	rep, err := research.Evaluate(ctx, research.Config{Symbol: *symbol, Timeframe: *timeframe, Capital: *capital, Costs: research.DefaultCosts(),
		DatasetSource: "csv:" + filepath.Base(*csvPath)}, candles, strats)
	if err != nil {
		return err
	}
	fmt.Printf("Dataset %s (%d candles), sha256 %s\n", *csvPath, len(candles), rep.DatasetSHA256)
	for _, w := range rep.Windows {
		fmt.Printf("  %-10s %s .. %s (%d bars)\n", w.Name, w.From.Format(time.RFC3339), w.To.Format(time.RFC3339), w.Bars)
	}
	fmt.Printf("\n%-24s %-10s %9s %8s %7s %9s %8s %8s\n", "strategy", "window", "return%", "maxDD", "trades", "ann.SR", "p", "p(Holm)")
	for _, r := range rep.Runs {
		if r.Error != "" {
			fmt.Printf("%-24s %-10s error: %s\n", r.Strategy, r.Window, r.Error)
			continue
		}
		sr, p, ph := "", "", ""
		if m := r.Metrics; m != nil {
			sr, p = fmt.Sprintf("%.2f", m.SharpeAnnualized), fmt.Sprintf("%.3f", m.PValue)
			if m.PValueHolm > 0 {
				ph = fmt.Sprintf("%.3f", m.PValueHolm)
			}
		}
		fmt.Printf("%-24s %-10s %9.2f %8.4f %7d %9s %8s %8s\n", r.Strategy, r.Window, r.ReturnPct, r.MaxDrawdown, r.Trades, sr, p, ph)
	}
	fmt.Printf("\nSelected: %q (%s)\n", rep.Selected, rep.SelectedReason)
	for _, wf := range rep.WalkForward {
		fmt.Printf("Walk-forward (%s, %d folds, held-out untouched): compounded out-of-sample %.2f%% vs buy-and-hold %.2f%%; %d/%d folds beat buy-and-hold\n",
			wf.Mode, len(wf.Folds), wf.CompoundedTestPct, wf.CompoundedHoldPct, wf.FoldsBeatingHold, len(wf.Folds))
	}
	for _, s := range rep.Sensitivity {
		fmt.Printf("Held-out return at %.0fx costs: %.2f%%\n", s.CostMultiplier, s.ReturnPct)
	}
	if len(rep.Causality) > 0 {
		fmt.Printf("LOOK-AHEAD DETECTED: %+v\n", rep.Causality)
	}
	fmt.Printf("Annualization: %s (%.0f bars per year)\n", rep.Manifest.Annualization, rep.Manifest.BarsPerYear)
	for _, c := range rep.Caveats {
		fmt.Println("Note:", c)
	}
	if *out != "" {
		data, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(*out, data, 0o644); err != nil {
			return err
		}
		fmt.Println("Report written to", *out)
	}
	return nil
}
