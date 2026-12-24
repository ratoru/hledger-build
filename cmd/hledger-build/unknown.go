package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/passes"
	"github.com/ratoru/hledger-build/internal/runner"
)

// unknownQuery selects uncategorized transactions: those posting to an
// account whose name contains "unknown", like the rules' default
// expenses:unknown.
const unknownQuery = "unknown"

// unknownTxn is one uncategorized transaction, with the CSV record it came
// from, so a rule can be written to match it.
type unknownTxn struct {
	Source string `json:"source"`
	// Rules is the rules file hledger used for this CSV; CategorizeIn is where
	// new rules go: the categorization.rules next to it, or else Rules itself.
	Rules        string `json:"rules,omitempty"`
	CategorizeIn string `json:"categorize_in,omitempty"`
	// File and Line locate the CSV record (or, for sources converted by a
	// custom script, the journal entry).
	File string `json:"file"`
	Line int    `json:"line"`
	// Record is the CSV record as hledger's whole-record matchers see it:
	// fields joined by commas, without quotes.
	Record      string `json:"record,omitempty"`
	Date        string `json:"date"`
	Description string `json:"description"`
	Account     string `json:"account"`
	Amount      string `json:"amount"`
}

func newUnknownCmd() *cobra.Command {
	var source, year string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "unknown",
		Short: "List uncategorized transactions, with the CSV records they came from",
		Long: `Lists every transaction that posts to an "unknown" account (eg
expenses:unknown), grouped by source. For each one it shows the CSV record
as hledger's rules see it, where it came from, and which rules file a rule for
it belongs in.

It converts the CSV files with the current rules, so rule edits show up
immediately, without rebuilding. Sources whose CSV files haven't been
preprocessed yet need a 'hledger-build' run first.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if err := checkHledgerVersion(cmd.Context(), cfg.HledgerBinary); err != nil {
				return err
			}
			txns, err := collectUnknown(cmd.Context(), cfg, source)
			if err != nil {
				return err
			}
			if year != "" {
				txns = slices.DeleteFunc(txns, func(t unknownTxn) bool { return !strings.HasPrefix(t.Date, year) })
			}
			if asJSON {
				return writeUnknownJSON(os.Stdout, txns)
			}
			return writeUnknownText(os.Stdout, txns)
		},
		SilenceUsage: true,
	}
	cmd.Flags().StringVar(&source, "source", "", "only this source, eg mybank/checking")
	cmd.Flags().StringVar(&year, "year", "", "only transactions dated in this year")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON instead of text")
	return cmd
}

// collectUnknown finds the uncategorized transactions of every source (or
// just the given one), sorted by source, file and line.
//
// Sources converted by hledger are re-read from their CSV files with their
// current rules, exactly as the build converts them. Sources converted by a
// custom script are read from the journals that script produced.
func collectUnknown(ctx context.Context, cfg *config.Config, source string) ([]unknownTxn, error) {
	if source != "" && !slices.Contains(cfg.DiscoveredSources, source) {
		return nil, fmt.Errorf("source %q not found; available: %s",
			source, strings.Join(cfg.DiscoveredSources, ", "))
	}
	steps, err := passes.GeneratePass1Steps(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("finding source files: %w", err)
	}

	var (
		results  = make([][]unknownTxn, len(steps))
		missing  []string
		g, gctx  = errgroup.WithContext(ctx)
		hasInput = func(path string) bool {
			_, statErr := os.Stat(filepath.Join(cfg.ProjectRoot, path))
			return statErr == nil
		}
	)
	g.SetLimit(cfg.Jobs)
	for i, step := range steps {
		if !step.IsIngestJournal || (source != "" && step.Source != source) {
			continue
		}
		args, ok := unknownArgs(cfg, step)
		if !ok {
			continue
		}
		// The data file is the last -f (an earlier one may be commodities.journal).
		if file := args[lastIndex(args, "-f")+1]; !hasInput(file) {
			missing = append(missing, file)
			continue
		}
		g.Go(func() error {
			txns, err := unknownFromStep(gctx, cfg, step, args)
			results[i] = txns
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("not built yet: %s\nrun 'hledger-build' first", strings.Join(missing, ", "))
	}

	txns := slices.Concat(results...)
	slices.SortStableFunc(txns, func(a, b unknownTxn) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	return txns, nil
}

// unknownArgs returns the hledger arguments that print a convert step's
// uncategorized transactions with their locations: the step's own arguments
// for an hledger conversion, or a read of its output journal otherwise.
func unknownArgs(cfg *config.Config, step runner.Step) ([]string, bool) {
	tail := []string{unknownQuery, "--locations", "-O", "csv"}
	if step.Command == cfg.HledgerBinary && len(step.Args) > 0 && step.Args[len(step.Args)-1] == "print" {
		return slices.Concat(step.Args, tail), true
	}
	if step.Output == "" {
		return nil, false
	}
	return slices.Concat([]string{"-n", "-f", step.Output, "print"}, tail), true
}

// unknownFromStep runs hledger for one convert step and turns its output into
// unknownTxns, attaching the CSV record each transaction came from.
func unknownFromStep(ctx context.Context, cfg *config.Config, step runner.Step, args []string) ([]unknownTxn, error) {
	cmd := exec.CommandContext(ctx, cfg.HledgerBinary, args...)
	cmd.Dir = cfg.ProjectRoot
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("hledger %s: %w%s", strings.Join(args, " "), err, exitStderr(err))
	}

	rules := ""
	if i := slices.Index(args, "--rules"); i >= 0 && i+1 < len(args) {
		rules = args[i+1]
	}
	txns, err := parseUnknownCSV(out, cfg.ProjectRoot)
	if err != nil {
		return nil, fmt.Errorf("reading hledger output for %s: %w", step.Output, err)
	}

	lines := map[string][]string{} // file → its lines, read once
	for i := range txns {
		t := &txns[i]
		t.Source = step.Source
		if rules == "" {
			continue // a custom conversion: the location is a journal entry
		}
		t.Rules = rules
		t.CategorizeIn = rules
		categorization := filepath.ToSlash(filepath.Join(filepath.Dir(rules), "categorization.rules"))
		if _, err := os.Stat(filepath.Join(cfg.ProjectRoot, categorization)); err == nil {
			t.CategorizeIn = categorization
		}
		if _, ok := lines[t.File]; !ok {
			lines[t.File], _ = readLines(filepath.Join(cfg.ProjectRoot, t.File))
		}
		if fl := lines[t.File]; t.Line >= 1 && t.Line <= len(fl) {
			t.Record = matcherRecord(fl[t.Line-1], separatorFor(t.File, filepath.Join(cfg.ProjectRoot, rules)))
		}
	}
	return txns, nil
}

// parseUnknownCSV reads `hledger print -O csv --locations` output, which has
// a row per posting, and returns one unknownTxn per uncategorized posting.
// File paths are made relative to projectRoot.
func parseUnknownCSV(data []byte, projectRoot string) ([]unknownTxn, error) {
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(records) == 0 {
		return nil, err
	}
	col := map[string]int{}
	for i, h := range records[0] {
		col[h] = i
	}
	for _, name := range []string{"date", "description", "comment", "account", "amount", "commodity"} {
		if _, ok := col[name]; !ok {
			return nil, fmt.Errorf("missing column %q in %q", name, records[0])
		}
	}

	var txns []unknownTxn
	for _, rec := range records[1:] {
		if len(rec) < len(records[0]) || !strings.Contains(rec[col["account"]], unknownQuery) {
			continue
		}
		file, line := parseLocation(rec[col["comment"]])
		if rel, err := filepath.Rel(projectRoot, file); err == nil && !strings.HasPrefix(rel, "..") {
			file = rel
		}
		txns = append(txns, unknownTxn{
			File:        filepath.ToSlash(file),
			Line:        line,
			Date:        rec[col["date"]],
			Description: rec[col["description"]],
			Account:     rec[col["account"]],
			Amount:      joinAmount(rec[col["amount"]], rec[col["commodity"]]),
		})
	}
	return txns, nil
}

// parseLocation extracts PATH and LINE from a "location: PATH:LINE" tag.
func parseLocation(comment string) (string, int) {
	for l := range strings.SplitSeq(comment, "\n") {
		loc, ok := strings.CutPrefix(strings.TrimSpace(l), "location: ")
		if !ok {
			continue
		}
		i := strings.LastIndex(loc, ":")
		if n, err := strconv.Atoi(loc[i+1:]); i > 0 && err == nil {
			return loc[:i], n
		}
		return loc, 0
	}
	return "", 0
}

// joinAmount writes a quantity with its commodity: "$20.01", "8.50 EUR".
func joinAmount(qty, commodity string) string {
	switch {
	case commodity == "":
		return qty
	case utf8.RuneCountInString(commodity) == 1 && !unicode.IsLetter([]rune(commodity)[0]):
		if neg, ok := strings.CutPrefix(qty, "-"); ok {
			return "-" + commodity + neg
		}
		return commodity + qty
	default:
		return qty + " " + commodity
	}
}

// matcherRecord reconstructs a CSV line the way hledger's whole-record
// matchers see it: values joined by commas, with enclosing quotes and the
// whitespace outside them removed.
func matcherRecord(line string, sep rune) string {
	var fields []string
	var field strings.Builder
	inQuotes, quoted := false, false
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case inQuotes && r == '"' && i+1 < len(runes) && runes[i+1] == '"':
			field.WriteRune('"') // an escaped quote
			i++
		case r == '"' && (inQuotes || strings.TrimSpace(field.String()) == ""):
			if !inQuotes {
				field.Reset() // drop whitespace before the opening quote
			}
			inQuotes, quoted = !inQuotes, true
		case !inQuotes && r == sep:
			fields = append(fields, finishField(field.String(), quoted))
			field.Reset()
			quoted = false
		case !inQuotes && quoted:
			// whitespace after a closing quote: dropped
		default:
			field.WriteRune(r)
		}
	}
	fields = append(fields, finishField(field.String(), quoted))
	return strings.Join(fields, ",")
}

// finishField trims an unquoted value; a quoted value is kept as written.
func finishField(v string, quoted bool) string {
	if quoted {
		return v
	}
	return strings.TrimSpace(v)
}

// separatorFor returns the field separator hledger uses for a data file: the
// rules file's separator rule if it has one, otherwise one chosen by the
// file's extension.
func separatorFor(dataFile, rulesFile string) rune {
	if lines, err := readLines(rulesFile); err == nil {
		for _, l := range lines {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "separator "); ok {
				switch v = strings.TrimSpace(v); strings.ToUpper(v) {
				case "TAB":
					return '\t'
				case "SPACE":
					return ' '
				default:
					if r, size := utf8.DecodeRuneInString(v); size > 0 {
						return r
					}
				}
			}
		}
	}
	switch strings.ToLower(filepath.Ext(dataFile)) {
	case ".tsv":
		return '\t'
	case ".ssv":
		return ';'
	}
	return ','
}

func readLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines, sc.Err()
}

// ── Output ─────────────────────────────────────────────────────────────────────

func writeUnknownJSON(w io.Writer, txns []unknownTxn) error {
	if txns == nil {
		txns = []unknownTxn{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(txns)
}

// writeUnknownText prints the transactions grouped by source. Within a
// source, repeated descriptions are grouped, most frequent first, since a
// rule for those categorizes the most.
func writeUnknownText(w io.Writer, txns []unknownTxn) error {
	if len(txns) == 0 {
		_, err := fmt.Fprintln(w, "No uncategorized transactions.")
		return err
	}
	var b strings.Builder
	for _, bySource := range groupBy(txns, func(t unknownTxn) string { return t.Source }) {
		first := bySource[0]
		fmt.Fprintf(&b, "%s: %d uncategorized\n", first.Source, len(bySource))
		if first.Rules != "" {
			fmt.Fprintf(&b, "  rules:         %s\n  add rules to:  %s\n", first.Rules, first.CategorizeIn)
		}
		groups := groupBy(bySource, func(t unknownTxn) string { return strings.ToLower(t.Description) })
		slices.SortStableFunc(groups, func(a, b []unknownTxn) int { return cmp.Compare(len(b), len(a)) })
		for _, g := range groups {
			fmt.Fprintf(&b, "\n  %s (%d)\n", g[0].Description, len(g))
			for _, t := range g {
				fmt.Fprintf(&b, "    %s  %-12s  %s:%d\n", t.Date, t.Amount, t.File, t.Line)
				if t.Record != "" {
					fmt.Fprintf(&b, "      %s\n", t.Record)
				}
			}
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// groupBy splits ts into groups with the same key, in order of first appearance.
func groupBy[T any](ts []T, key func(T) string) [][]T {
	var order []string
	groups := map[string][]T{}
	for _, t := range ts {
		k := key(t)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], t)
	}
	out := make([][]T, len(order))
	for i, k := range order {
		out[i] = groups[k]
	}
	return out
}

// lastIndex returns the index of the last occurrence of v in s, or -1.
func lastIndex(s []string, v string) int {
	for i, x := range slices.Backward(s) {
		if x == v {
			return i
		}
	}
	return -1
}
