package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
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
		{"Overview", "overview.html", "net worth, income, holdings"},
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
