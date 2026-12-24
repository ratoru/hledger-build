package passes

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/runner"
)

// yearDir matches the name of a raw/{year} directory.
var yearDir = regexp.MustCompile(`^[0-9]{4}$`)

// isDataFile reports whether hledger can convert a file, going by its
// extension: comma-, tab- or semicolon-separated values.
func isDataFile(name string) bool {
	return slices.Contains([]string{".csv", ".tsv", ".ssv"}, strings.ToLower(filepath.Ext(name)))
}

// SkippedInputs describes the files under each source's raw directory that
// the build ignores, though they were probably meant to be converted: data
// files outside raw/{year}/, and a source with only files hledger can't read.
// Years left out on purpose, with first_year or current_year, don't count.
func SkippedInputs(cfg *config.Config) ([]string, error) {
	var skipped []string
	for _, name := range cfg.DiscoveredSources {
		srcDir := filepath.Join(cfg.ProjectRoot, cfg.Directories.Sources, filepath.FromSlash(name))
		rawDir := filepath.Join(srcDir, cfg.Directories.Raw)
		anyType := findScript(srcDir, convertScript) != ""

		var unreadable []string
		hasData := false
		err := filepath.WalkDir(rawDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || filepath.Ext(path) == ".rules" {
				return nil
			}
			shown, err := filepath.Rel(cfg.ProjectRoot, path)
			if err != nil {
				return err
			}
			shown = filepath.ToSlash(shown)
			if !anyType && !isDataFile(path) {
				unreadable = append(unreadable, shown)
				return nil
			}
			hasData = true
			parent := filepath.Dir(path)
			if filepath.Dir(parent) != rawDir || !yearDir.MatchString(filepath.Base(parent)) {
				skipped = append(skipped, fmt.Sprintf("%s is not converted: move it to %s/%s/%s/<year>/",
					shown, cfg.Directories.Sources, name, cfg.Directories.Raw))
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", name, err)
		}
		if !hasData {
			for _, f := range unreadable {
				skipped = append(skipped, f+" is not converted: hledger reads only .csv, .tsv and .ssv files, "+
					"so export one of those, or add a convert script to the source")
			}
		}
	}
	return skipped, nil
}

// OverlappingInputs describes the pairs of files of one source whose
// converted journals have transactions in common, as when two downloaded
// statements cover some of the same days: those are counted twice. Identical
// transactions within one file are fine (two equal coffees in a day).
// Journals that aren't built yet are left out.
func OverlappingInputs(cfg *config.Config, steps []runner.Step) ([]string, error) {
	type file struct {
		source, input string
		entries       map[string]int // transaction text → number of times
	}
	var files []file
	for _, s := range steps {
		if !s.IsIngestJournal {
			continue
		}
		data, err := os.ReadFile(filepath.Join(cfg.ProjectRoot, filepath.FromSlash(s.Output)))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files = append(files, file{s.Source, s.Deps[0], journalEntries(string(data))})
	}

	type pair struct{ a, b int }
	var pairs []pair
	shared := map[pair][]string{} // files with transactions in common → their dates
	seenIn := map[string][]int{}  // source and transaction → files it is in
	for i, f := range files {
		for text, n := range f.entries {
			key := f.source + "\x00" + text
			for _, j := range seenIn[key] {
				p := pair{j, i}
				if shared[p] == nil {
					pairs = append(pairs, p)
				}
				date, _, _ := strings.Cut(text, " ")
				for range min(n, files[j].entries[text]) {
					shared[p] = append(shared[p], date)
				}
			}
			seenIn[key] = append(seenIn[key], i)
		}
	}

	var overlaps []string
	for _, p := range pairs {
		dates := shared[p]
		overlaps = append(overlaps, fmt.Sprintf(
			"%s and %s have %d identical transaction(s), dated %s to %s: if the statements overlap, these are counted twice",
			files[p.a].input,
			files[p.b].input,
			len(dates),
			slices.Min(dates),
			slices.Max(dates),
		))
	}
	slices.Sort(overlaps)
	return overlaps, nil
}

// journalEntries counts the transactions in a journal whose entries are
// separated by blank lines, as hledger prints them.
func journalEntries(journal string) map[string]int {
	entries := map[string]int{}
	for text := range strings.SplitSeq(strings.ReplaceAll(journal, "\r\n", "\n"), "\n\n") {
		if text = strings.TrimSpace(text); text != "" && text[0] >= '0' && text[0] <= '9' {
			entries[text]++
		}
	}
	return entries
}
