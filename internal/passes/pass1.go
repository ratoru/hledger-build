// Package passes implements step generation for the two-pass pipeline.
package passes

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/discovery"
	"github.com/ratoru/hledger-build/internal/runner"
)

// Script names that hledger-build looks for in a source directory.
const (
	preprocessScript = "preprocess"
	convertScript    = "convert"
)

// GeneratePass1Steps generates the ingest steps (Pass 1) for every discovered
// source. Each source's files go through a fixed pipeline:
//
//	raw/{year}/FILE  →[preprocess]→  cleaned/{year}/FILE  →[convert]→  journal/{year}/BASE.journal
//
// preprocess runs only if the source directory has a preprocess script.
// convert is hledger with the source's main.rules, or the source's convert
// script if it has one. Without a convert script only .csv, .tsv and .ssv files
// are read;
// with one, every file in raw/{year}/ except hidden ones.
func GeneratePass1Steps(ctx context.Context, cfg *config.Config) ([]runner.Step, error) {
	if cfg.FirstYear == 0 && cfg.CurrentYear == 0 {
		return nil, nil
	}
	rulesDeps := map[string][]string{} // rules file → the rules files it reads
	var steps []runner.Step
	for _, sourceName := range cfg.DiscoveredSources {
		srcSteps, err := sourceSteps(ctx, cfg, sourceName, rulesDeps)
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", sourceName, err)
		}
		steps = append(steps, srcSteps...)
	}
	return steps, nil
}

// source describes one source directory, as the steps for its files need it.
type source struct {
	name       string
	dir        string // project-root-relative, slash-separated
	absDir     string
	preprocess string // "./preprocess" (or a Windows variant), or ""
	convert    string // "./convert" (or a Windows variant), or ""
	extraDeps  []string
}

// sourceSteps returns the steps for every input file of one source.
func sourceSteps(
	ctx context.Context, cfg *config.Config, sourceName string, rulesDeps map[string][]string,
) ([]runner.Step, error) {
	src := source{
		name:   sourceName,
		dir:    cfg.Directories.Sources + "/" + sourceName,
		absDir: filepath.Join(cfg.ProjectRoot, cfg.Directories.Sources, filepath.FromSlash(sourceName)),
	}
	src.preprocess = findScript(src.absDir, preprocessScript)
	src.convert = findScript(src.absDir, convertScript)
	for _, dep := range cfg.Sources[sourceName].ExtraDeps {
		src.extraDeps = append(src.extraDeps, src.dir+"/"+filepath.ToSlash(dep))
	}

	var steps []runner.Step
	for year := cfg.FirstYear; year <= cfg.CurrentYear; year++ {
		yearStr := strconv.Itoa(year)
		inputs, err := rawInputs(filepath.Join(src.absDir, cfg.Directories.Raw, yearStr), src.convert != "")
		if err != nil {
			return nil, err
		}
		byBase := map[string]string{} // lower case, as file systems may ignore case
		for _, name := range inputs {
			input := src.dir + "/" + cfg.Directories.Raw + "/" + yearStr + "/" + name
			if src.preprocess != "" {
				cleaned := src.dir + "/" + cfg.Directories.Cleaned + "/" + yearStr + "/" + name
				steps = append(steps, scriptStep(src, src.preprocess, input, cleaned, false))
				input = cleaned
			}
			base := strings.TrimSuffix(name, filepath.Ext(name))
			if other, ok := byBase[strings.ToLower(base)]; ok {
				return nil, fmt.Errorf(
					"%s and %s in %s/%s/%s would both be converted to %s.journal: rename one of them",
					other,
					name,
					src.dir,
					cfg.Directories.Raw,
					yearStr,
					base,
				)
			}
			byBase[strings.ToLower(base)] = name
			output := src.dir + "/" + cfg.Directories.Journal + "/" + yearStr + "/" + base + ".journal"
			if src.convert != "" {
				steps = append(steps, scriptStep(src, src.convert, input, output, true))
				continue
			}
			step, err := hledgerConvertStep(ctx, cfg, src, input, output, rulesDeps)
			if err != nil {
				return nil, err
			}
			steps = append(steps, step)
		}
	}
	return steps, nil
}

// rawInputs lists the input file names in a raw/{year} directory, sorted:
// those hledger can read, or with anyType every file except hidden ones. A missing
// directory has none.
func rawInputs(dir string, anyType bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if anyType || isDataFile(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// scriptStep runs a source's preprocess or convert script on input, from the
// source directory, capturing its stdout as output. The script itself is a
// dependency too (see runner.ComputeHash).
func scriptStep(src source, script, input, output string, isJournal bool) runner.Step {
	return runner.Step{
		ID:              output,
		Output:          output,
		Deps:            slices.Concat([]string{input}, src.extraDeps),
		Command:         script,
		Args:            []string{strings.TrimPrefix(input, src.dir+"/")},
		Cwd:             src.dir,
		CaptureStdout:   true,
		Pass:            1,
		IsIngestJournal: isJournal,
		Source:          src.name,
	}
}

// hledgerConvertStep converts a CSV file with hledger:
// `hledger -n [-f commodities.journal] -f INPUT [--rules RULES] print`.
// The rules are the file's own FILE.csv.rules if the source directory has one,
// or else the source's main.rules, or else INPUT.rules, next to the file. The rules files hledger reads (with their
// includes) are dependencies. -n stops a hledger.conf file from changing the
// output; commodities.journal, if present, gives the output its number
// formats.
func hledgerConvertStep(
	ctx context.Context, cfg *config.Config, src source, input, output string, rulesDeps map[string][]string,
) (runner.Step, error) {
	rules := config.MainRulesFile(cfg.ProjectRoot, cfg.Directories, src.name)
	ext := filepath.Ext(input)
	base := strings.TrimSuffix(filepath.Base(input), ext)
	if perFile := src.dir + "/" + base + strings.ToLower(ext) + ".rules"; fileExists(cfg.ProjectRoot, perFile) {
		rules = perFile
	} else if rules == "" && fileExists(cfg.ProjectRoot, input+".rules") {
		rules = input + ".rules"
	}

	deps := []string{input}
	args := []string{"-n"}
	if fileExists(cfg.ProjectRoot, "commodities.journal") {
		args = append(args, "-f", "commodities.journal")
		deps = append(deps, "commodities.journal")
	}
	args = append(args, "-f", input)
	if rules != "" {
		args = append(args, "--rules", rules)
		rd, ok := rulesDeps[rules]
		if !ok {
			var err error
			rd, err = discovery.RulesFiles(ctx, cfg.HledgerBinary, cfg.ProjectRoot, rules)
			if err != nil {
				return runner.Step{}, err
			}
			for i, d := range rd {
				rd[i] = filepath.ToSlash(d)
			}
			rulesDeps[rules] = rd
		}
		deps = append(deps, rd...)
	}
	args = append(args, "print")

	return runner.Step{
		ID:              output,
		Output:          output,
		Deps:            slices.Concat(deps, src.extraDeps),
		Command:         cfg.HledgerBinary,
		Args:            args,
		CaptureStdout:   true,
		Pass:            1,
		IsIngestJournal: true,
		Source:          src.name,
	}, nil
}

// findScript returns "./NAME" if the directory has an executable script of
// that name, or else "". On Windows, NAME.bat, NAME.cmd and NAME.ps1 are
// tried too.
func findScript(dir, name string) string {
	candidates := []string{name}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, name+".bat", name+".cmd", name+".ps1")
	}
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(dir, c)); err == nil && !info.IsDir() {
			return "./" + c
		}
	}
	return ""
}

// fileExists reports whether a project-root-relative path exists.
func fileExists(projectRoot, rel string) bool {
	_, err := os.Stat(filepath.Join(projectRoot, filepath.FromSlash(rel)))
	return err == nil
}
