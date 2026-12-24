package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/runner"
)

//go:embed index.html.tmpl
var indexTemplateText string

//go:embed hledger.css
var defaultStylesheet []byte

type indexLink struct{ Name, Href, Note string }

type indexYear struct {
	Year  int
	Links []indexLink
}

type indexPage struct {
	AllYears []indexLink
	Years    []indexYear
	Custom   []indexLink
}

// writeReportsIndex writes reports/index.html, linking every report that the
// given pass 2 steps produce and that exists on disk. It is rewritten only
// when its content changes.
func writeReportsIndex(cfg *config.Config, steps []runner.Step) error {
	reportsDir := filepath.Join(cfg.ProjectRoot, cfg.Directories.Reports)
	prefix := cfg.Directories.Reports + "/"

	exists := map[string]bool{}
	for _, s := range steps {
		if _, err := os.Stat(filepath.Join(cfg.ProjectRoot, s.Output)); err == nil {
			exists[s.Output] = true
		}
	}
	link := func(name, file, note string) (indexLink, bool) {
		return indexLink{Name: name, Href: file, Note: note}, exists[prefix+file]
	}

	var page indexPage
	known := map[string]bool{}
	for _, c := range []struct{ name, file, note string }{
		{"Overview", "overview.html", "net worth, income, spending, holdings"},
		{"Metrics", "metrics.html", "savings rate, net worth, runway per year"},
	} {
		known[prefix+c.file] = true
		if l, ok := link(c.name, c.file, c.note); ok {
			page.AllYears = append(page.AllYears, l)
		}
	}
	for year := cfg.CurrentYear; year >= cfg.FirstYear; year-- {
		y := strconv.Itoa(year)
		entry := indexYear{Year: year}
		for _, c := range []struct{ name, file, note string }{
			{"Dashboard", y + ".html", "income, spending, balances"},
			{"Metrics", y + "-metrics.html", "savings rate, net worth, runway"},
			{"Transactions", y + "-all.journal", "journal"},
			{"Uncategorized", y + "-unknown.journal", "journal"},
		} {
			known[prefix+c.file] = true
			if l, ok := link(c.name, c.file, c.note); ok {
				if strings.HasSuffix(c.file, "-unknown.journal") {
					l.Note = cmp.Or(countTransactions(filepath.Join(reportsDir, c.file)), l.Note)
				}
				entry.Links = append(entry.Links, l)
			}
		}
		if len(entry.Links) > 0 {
			page.Years = append(page.Years, entry)
		}
	}

	for _, s := range steps {
		if known[s.Output] || !exists[s.Output] || !strings.HasPrefix(s.Output, prefix) {
			continue
		}
		file := strings.TrimPrefix(s.Output, prefix)
		page.Custom = append(page.Custom, indexLink{Name: file, Href: file})
	}
	slices.SortFunc(page.Custom, func(a, b indexLink) int { return strings.Compare(a.Name, b.Name) })

	var buf bytes.Buffer
	tmpl, err := template.New("index").Parse(indexTemplateText)
	if err != nil {
		return fmt.Errorf("parsing index template: %w", err)
	}
	if err := tmpl.Execute(&buf, page); err != nil {
		return fmt.Errorf("rendering reports index: %w", err)
	}
	if err := os.MkdirAll(reportsDir, 0o755); err != nil {
		return fmt.Errorf("creating reports dir: %w", err)
	}
	_, err = runner.WriteFileChanged(filepath.Join(reportsDir, "index.html"), buf.Bytes())
	return err
}

// writeDefaultStylesheet writes reports/hledger.css, which every HTML report
// of hledger links, unless it exists: it is the user's to change.
func writeDefaultStylesheet(cfg *config.Config) error {
	reportsDir := filepath.Join(cfg.ProjectRoot, cfg.Directories.Reports)
	if err := os.MkdirAll(reportsDir, 0o755); err != nil {
		return fmt.Errorf("creating reports dir: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(reportsDir, "hledger.css"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("writing hledger.css: %w", err)
	}
	if _, err := f.Write(defaultStylesheet); err != nil {
		_ = f.Close()
		return fmt.Errorf("writing hledger.css: %w", err)
	}
	return f.Close()
}

// countTransactions describes how many transactions a journal printed by
// 'hledger print' holds, eg "3 transactions" or "none": each starts with its
// date, at the start of a line. It returns "" if it can't read the file.
func countTransactions(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	n := 0
	for line := range strings.Lines(string(data)) {
		if line[0] >= '0' && line[0] <= '9' {
			n++
		}
	}
	switch n {
	case 0:
		return "none"
	case 1:
		return "1 transaction"
	}
	return strconv.Itoa(n) + " transactions"
}
