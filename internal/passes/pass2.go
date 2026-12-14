package passes

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/discovery"
	"github.com/ratoru/hledger-build/internal/runner"
)

// GeneratePass2Steps generates all report steps (Pass 2).
//
// Every report reads the single main journal; per-year reports select their
// year with -p. For each year in [FirstYear, CurrentYear] it produces:
//   - {year}-all.journal and {year}-unknown.journal (plain text, for diffs)
//   - {year}.html, the year dashboard (one 'hledger run -O html')
//   - {year}-metrics.html, hledger-build's own metrics report, per month
//
// plus overview.html and metrics.html (per year) across all years, and one
// step per custom report.
//
// Every step depends on all files the main journal includes, because any
// file can contain transactions for any year (eg a statement spanning New
// Year), and balance reports accumulate history from earlier years.
func GeneratePass2Steps(ctx context.Context, cfg *config.Config) ([]runner.Step, error) {
	if cfg.FirstYear == 0 || cfg.CurrentYear == 0 {
		return nil, nil
	}

	deps, err := mainJournalDeps(ctx, cfg)
	if err != nil {
		return nil, err
	}
	reports := cfg.Directories.Reports
	var steps []runner.Step

	hledgerStep := func(output string, args ...string) runner.Step {
		return runner.Step{
			ID:            output,
			Output:        output,
			Deps:          deps,
			Command:       cfg.HledgerBinary,
			Args:          append(hledgerBaseArgs(cfg), args...),
			CaptureStdout: true,
			Pass:          2,
		}
	}

	for year := cfg.FirstYear; year <= cfg.CurrentYear; year++ {
		yearStr := strconv.Itoa(year)
		period := []string{"-p", yearStr}

		for _, b := range []struct {
			report config.BuiltinReport
			output string
		}{
			{cfg.Reports.Transactions, reports + "/" + yearStr + "-all.journal"},
			{cfg.Reports.Unknown, reports + "/" + yearStr + "-unknown.journal"},
		} {
			if b.report.Enabled {
				steps = append(steps, hledgerStep(b.output, slices.Concat(b.report.Args, period)...))
			}
		}

		if cfg.Reports.Year.Enabled {
			sections := slices.Clone(cfg.Reports.Year.Sections)
			if cfg.Reports.Budget.Enabled {
				sections = append(sections, cfg.Reports.Budget.Args)
			}
			args := slices.Concat([]string{"run"}, period, dashboardArgs("Finances "+yearStr, sections))
			steps = append(steps, hledgerStep(reports+"/"+yearStr+".html", args...))
		}

		if cfg.Reports.Metrics.Enabled && cfg.SelfBinary != "" {
			steps = append(steps, metricsStep(cfg, reports+"/"+yearStr+"-metrics.html", deps, "--year", yearStr))
		}
	}

	if cfg.Reports.Metrics.Enabled && cfg.SelfBinary != "" {
		years := fmt.Sprintf("%d-%d", cfg.FirstYear, cfg.CurrentYear)
		steps = append(steps, metricsStep(cfg, reports+"/metrics.html", deps, "--years", years))
	}

	if cfg.Reports.Overview.Enabled {
		// An explicit end date keeps the page reproducible: without one, hledger
		// reports up to today (eg "Holdings on <today>"). Only an end date: with
		// a start date, holdings shows gains during the period instead of since
		// purchase.
		end := []string{"-e", strconv.Itoa(cfg.CurrentYear + 1)}
		args := slices.Concat([]string{"run"}, end, dashboardArgs("All years", cfg.Reports.Overview.Sections))
		steps = append(steps, hledgerStep(reports+"/overview.html", args...))
	}

	steps = append(steps, generateCustomReportSteps(cfg, deps)...)

	return steps, nil
}

// metricsStep runs hledger-build's own metrics command, per month of a year
// (--year) or per year (--years). Every setting is passed explicitly, so that
// changing one rebuilds the report, and so that the command gets them even
// when --config names a file it cannot find on its own. That includes which
// other pages exist, for the links between them.
func metricsStep(cfg *config.Config, output string, deps []string, period ...string) runner.Step {
	mc := cfg.Reports.Metrics
	return runner.Step{
		ID:      output,
		Output:  output,
		Deps:    deps,
		Command: cfg.SelfBinary,
		Args: slices.Concat([]string{"metrics", "--file", cfg.MainJournal}, period, []string{
			"--format", "html",
			"--fire-factor", strconv.Itoa(mc.FireFactor),
			"--exclude-expenses", strings.Join(mc.Accounts.ExcludeExpenses, ","),
			"--exclude-revenue", strings.Join(mc.Accounts.ExcludeRevenue, ","),
			"--cash-assets", mc.Accounts.CashAssets,
			"--currency", mc.Currency,
			"--age", strconv.Itoa(mc.Age),
			"--link-years", fmt.Sprintf("%d-%d", cfg.FirstYear, cfg.CurrentYear),
			"--link-dashboard=" + strconv.FormatBool(cfg.Reports.Year.Enabled),
		}),
		CaptureStdout: true,
		Pass:          2,
	}
}

// mainJournalDeps returns the main journal and every file it transitively
// includes, as project-root-relative paths.
func mainJournalDeps(ctx context.Context, cfg *config.Config) ([]string, error) {
	deps, err := discovery.GetIncludes(ctx, cfg.HledgerBinary, cfg.ProjectRoot, cfg.MainJournal)
	if err != nil {
		return nil, fmt.Errorf("getting includes for %s: %w%s", cfg.MainJournal, err, generatedJournalHint(cfg, err))
	}
	if len(deps) == 0 {
		return nil, fmt.Errorf("%s not found in %s; create it or set main_journal in hledger-build.toml",
			cfg.MainJournal, cfg.ProjectRoot)
	}
	for i, d := range deps {
		deps[i] = filepath.ToSlash(d)
	}
	return deps, nil
}

// generatedJournalHint returns advice for when hledger can't read the main
// journal because of a custom report's output, or "".
func generatedJournalHint(cfg *config.Config, err error) string {
	for _, cr := range cfg.CustomReports {
		out := resolveCustomOutput(cfg.Directories.Reports, cr.Output)
		if strings.Contains(err.Error(), filepath.FromSlash(out)+":") {
			return fmt.Sprintf("\n%s is made by custom report %q. Fix it by hand, or empty it "+
				"(eg ': > %s') and run 'hledger-build --force' to regenerate it.", out, cr.Name, out)
		}
	}
	return ""
}

// hledgerBaseArgs returns the arguments every hledger invocation starts with:
// -n, so that a hledger.conf file can't silently change the reports, and the
// main journal.
func hledgerBaseArgs(cfg *config.Config) []string {
	return []string{"-n", "-f", cfg.MainJournal}
}

// dashboardArgs returns the 'hledger run' arguments that render the given
// sections as one HTML page on stdout, headed by title.
func dashboardArgs(title string, sections [][]string) []string {
	args := []string{"-O", "html", "--", "echo", title}
	for _, sec := range sections {
		if len(sec) == 0 {
			continue
		}
		args = append(args, "--")
		args = append(args, sec...)
	}
	return args
}

// generateCustomReportSteps generates one step per custom report. Each
// depends on the main journal and everything it includes (journalDeps).
//
// A report whose output the main journal includes is a generated journal (eg
// mortgage interest computed from the other transactions). Its own output,
// and any other generated journal, are left out of its dependencies, which
// would otherwise be circular; every other step depends on it, so it runs
// first.
func generateCustomReportSteps(cfg *config.Config, journalDeps []string) []runner.Step {
	included := make(map[string]bool, len(journalDeps))
	for _, d := range journalDeps {
		included[d] = true
	}
	generated := map[string]bool{}
	for _, cr := range cfg.CustomReports {
		if out := resolveCustomOutput(cfg.Directories.Reports, cr.Output); included[out] {
			generated[out] = true
		}
	}

	steps := make([]runner.Step, 0, len(cfg.CustomReports))
	for _, cr := range cfg.CustomReports {
		output := resolveCustomOutput(cfg.Directories.Reports, cr.Output)
		deps := journalDeps
		if generated[output] {
			deps = slices.DeleteFunc(slices.Clone(journalDeps), func(d string) bool { return generated[d] })
		}
		command, args := customCommand(cfg, cr.Script, cr.Args)
		step := runner.Step{
			ID:            output,
			Output:        output,
			Deps:          deps,
			Command:       command,
			Args:          args,
			CaptureStdout: true,
			Pass:          2,
		}
		if generated[output] {
			step.CheckOutput = journalSyntaxCheck(cfg, output)
		}
		steps = append(steps, step)
	}
	return steps
}

// journalSyntaxCheck returns a check that a generated journal can be read by
// hledger. An unreadable one would break every report, and the planning of
// the next build, which reads the main journal's includes.
func journalSyntaxCheck(cfg *config.Config, output string) func(context.Context, []byte) error {
	return func(ctx context.Context, data []byte) error {
		dir := filepath.Join(cfg.ProjectRoot, filepath.Dir(filepath.FromSlash(output)))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		// Next to the real output, so that relative includes in it resolve.
		tmp, err := os.CreateTemp(dir, ".hledger-build-check-*.journal")
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(tmp.Name()) }()
		if _, err := tmp.Write(data); err != nil {
			_ = tmp.Close()
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		_, err = discovery.Files(ctx, cfg.HledgerBinary, cfg.ProjectRoot, "-f", tmp.Name())
		return err
	}
}

// customCommand resolves a custom report's script. "hledger" means the
// configured hledger binary, run with -n so a hledger.conf can't change the
// result.
func customCommand(cfg *config.Config, script string, args []string) (string, []string) {
	if script == "hledger" {
		return cfg.HledgerBinary, slices.Concat([]string{"-n"}, args)
	}
	return script, args
}

// resolveCustomOutput normalises a custom report output to a project-root-relative path.
// A "./" prefix means project-root-relative (e.g. "./sources/prices/2026/USD.prices").
// Everything else (bare name or subpath) is placed under the reports directory.
func resolveCustomOutput(reportsDir, output string) string {
	if strings.HasPrefix(output, "./") {
		return output[2:]
	}
	return reportsDir + "/" + output
}
