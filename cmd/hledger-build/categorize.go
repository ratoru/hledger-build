package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/ratoru/hledger-build/internal/config"
)

// ifBlock represents a single if-block in a categorization rules file.
type ifBlock struct {
	preComments []string // ";" or blank lines immediately before the `if` line
	matchers    []string // index 0: pattern on `if` line; rest: continuation lines
	assignments []string // indented lines: "  account2 ...", "  comment  ..."
}

// fzfPrintQuery makes fzf print the typed query before the selection.
const fzfPrintQuery = "--print-query"

func newCategorizeCmd() *cobra.Command {
	var source string
	cmd := &cobra.Command{
		Use:   "categorize",
		Short: "Interactively categorize expenses:unknown transactions using fzf.",
		Long: `Interactively categorize expenses:unknown transactions using fzf.

For each round, you will be prompted three times:

  1. Pattern  — type a grep regex that matches one or more raw CSV lines
               from the transactions you want to categorize (e.g. "amazon",
               "PAYROLL", "grocery|restaurant"). The preview updates live
               as you type so you can see which lines match.

  2. Account  — pick the target account from accounts.journal. Type to
               filter, then press Enter to confirm.

  3. Comment  — optionally attach a comment to the rule. Press Enter to
               skip.

After each round the rule is written to categorization.rules (which is
included in main.rules automatically), and the remaining unknown
transactions are recounted. The loop repeats until none remain.

Requires fzf to be installed and available in PATH. To list uncategorized
transactions without fzf, use 'hledger-build unknown'. AI agents should use
'hledger-build unknown --json' and edit categorization.rules (see AGENTS.md).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCategorize(cmd.Context(), source)
		},
		SilenceUsage: true,
	}
	cmd.Flags().
		StringVar(&source, "source", "", "source to categorize, eg mybank/checking (default: pick one with fzf)")
	return cmd
}

func runCategorize(ctx context.Context, source string) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if _, err := exec.LookPath("fzf"); err != nil {
		return errors.New(
			"fzf not found in PATH — install fzf to use 'categorize', or use 'hledger-build unknown'\n" +
				"  https://github.com/junegunn/fzf",
		)
	}

	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := checkHledgerVersion(ctx, cfg.HledgerBinary); err != nil {
		return err
	}

	src, err := selectSource(ctx, cfg, source)
	if err != nil {
		return err
	}

	_, _ = color.New(color.Faint).Println("Loading uncategorized transactions...")

	absSourceDir := filepath.Join(cfg.ProjectRoot, cfg.Directories.Sources, filepath.FromSlash(src))
	absMainRules := filepath.Join(absSourceDir, "main.rules")
	categorizationRules := filepath.Join(absSourceDir, "categorization.rules")

	accounts, err := loadDeclaredAccounts(cfg.ProjectRoot)
	if err != nil {
		_, _ = color.New(color.FgYellow).Fprintf(os.Stderr, "warning: could not load accounts.journal: %v\n", err)
		accounts = []string{}
	}

	// displayRows are the uncategorized CSV records, as rule matchers see them.
	loadRows := func() ([]string, error) {
		txns, err := collectUnknown(ctx, cfg, src)
		if err != nil {
			return nil, err
		}
		var rows []string
		for _, t := range txns {
			row := cmp.Or(t.Record, t.Date+" "+t.Description)
			if !slices.Contains(rows, row) {
				rows = append(rows, row)
			}
		}
		return rows, nil
	}
	displayRows, err := loadRows()
	if err != nil {
		return err
	}
	if len(displayRows) == 0 {
		_, _ = color.New(color.FgGreen).Fprint(os.Stderr, "✓")
		fmt.Println(" No unknown transactions found — nothing to categorize.")
		return nil
	}

	tmpDir, err := os.MkdirTemp("", "hledger-build-*")
	if err != nil {
		return fmt.Errorf("creating temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	displayFile := filepath.Join(tmpDir, "display.csv")

	for len(displayRows) > 0 {
		if err := writeLines(displayFile, displayRows); err != nil {
			return err
		}

		grepReload := "reload(grep --color=always -iE -- {q} " + shellEscape(displayFile) + " || echo '(no matches)')"
		listLabelBind := fmt.Sprintf(
			"result:transform-list-label:if [[ -z $FZF_QUERY ]]; then echo ' CSV Transactions (%d) '; else echo \" $FZF_MATCH_COUNT matches \"; fi",
			len(displayRows),
		)

		result, fzfErr := fzfRun(ctx, []string{
			"--disabled",
			"--ansi",
			fzfPrintQuery,
			"--bind=change:" + grepReload,
			"--bind=" + listLabelBind,
			"--border-label= Categorize transactions ",
			"--input-label= regex ",
			"--header=Write an hledger matcher regex. Example: ama?zo?n",
			"--ghost=h?ledger",
		}, strings.Join(displayRows, "\n"))
		if fzfErr != nil {
			return fzfErr
		}

		matcher, _, _ := strings.Cut(strings.TrimSpace(result), "\n")
		if matcher = strings.TrimSpace(matcher); matcher == "" {
			return errors.New("no matcher entered")
		}
		account, err := fzfPickDeclaredAccount(ctx, accounts, matcher)
		if err != nil {
			return err
		}
		comment, err := fzfPickCategorizationComment(ctx, absSourceDir, matcher, account)
		if err != nil {
			return err
		}

		if err := writeCategorizationRule(categorizationRules, matcher, account, comment); err != nil {
			return fmt.Errorf("writing categorization rule: %w", err)
		}
		if err := appendIfAbsent(absMainRules, "include categorization.rules"); err != nil {
			_, _ = color.New(color.FgYellow).
				Fprintf(os.Stderr, "warning: could not add 'include categorization.rules': %v\n", err)
		}
		_, _ = color.New(color.FgGreen).Fprint(os.Stderr, "✓")
		fmt.Println(" Rule saved. Recounting...")

		if displayRows, err = loadRows(); err != nil {
			return err
		}
	}

	_, _ = color.New(color.FgGreen).Fprint(os.Stderr, "✓")
	fmt.Printf(" All transactions categorized!\n  Rules saved to: %s\n", categorizationRules)
	return nil
}

// ── Source selection ───────────────────────────────────────────────────────────

// selectSource returns the source to use. If source is non-empty it is
// validated against the discovered list; otherwise the user picks one.
func selectSource(ctx context.Context, cfg *config.Config, source string) (string, error) {
	if len(cfg.DiscoveredSources) == 0 {
		return "", errors.New("no sources discovered; add CSV files under sources/ first")
	}
	if source != "" {
		if !slices.Contains(cfg.DiscoveredSources, source) {
			return "", fmt.Errorf(
				"source %q not found; available: %s",
				source,
				strings.Join(cfg.DiscoveredSources, ", "),
			)
		}
		return source, nil
	}
	if len(cfg.DiscoveredSources) == 1 {
		return cfg.DiscoveredSources[0], nil
	}
	result, err := fzfRun(ctx, []string{
		"--border-label= Select source ",
		"--input-label= Source Dir ",
		"--list-label= Sources ",
		"--header=Multiple sources found — pick one to categorize",
	}, strings.Join(cfg.DiscoveredSources, "\n"))
	if err != nil {
		return "", err
	}
	result = strings.TrimSpace(result)
	if result == "" {
		return "", errors.New("no source selected")
	}
	return result, nil
}

// ── Account loading ────────────────────────────────────────────────────────────

// loadDeclaredAccounts reads projectRoot/accounts.journal and returns the
// account names declared with "account <name>" directives.
func loadDeclaredAccounts(projectRoot string) ([]string, error) {
	accountsPath := filepath.Join(projectRoot, "accounts.journal")
	data, err := os.ReadFile(accountsPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var accounts []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := sc.Text()
		if i := strings.Index(line, " ;"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		name, ok := strings.CutPrefix(line, "account ")
		if !ok {
			continue
		}
		if name = strings.TrimSpace(name); name != "" {
			accounts = append(accounts, name)
		}
	}
	return accounts, nil
}

// ── categorization.rules parser/writer ────────────────────────────────────────

// parseCategorizationRules parses a categorization.rules file and returns its
// preamble lines and if-blocks. Returns nil, nil, nil if the file does not exist.
func parseCategorizationRules(path string) ([]string, []ifBlock, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}

	var preamble []string
	var blocks []ifBlock
	var pending []string
	seenIf := false
	inAssignments := false
	var cur ifBlock

	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		isIndented := len(line) > 0 && (line[0] == ' ' || line[0] == '\t')
		isBlankorComment := trimmed == "" || strings.HasPrefix(trimmed, ";")

		if trimmed == "if" || strings.HasPrefix(trimmed, "if ") {
			if seenIf && len(cur.matchers) > 0 {
				blocks = append(blocks, cur)
			}
			seenIf = true
			inAssignments = false
			cur = ifBlock{preComments: pending}
			if pattern, ok := strings.CutPrefix(trimmed, "if "); ok {
				cur.matchers = []string{pattern}
			}
			pending = nil
			continue
		}

		if !seenIf {
			preamble = append(preamble, line)
			continue
		}

		if isIndented {
			cur.assignments = append(cur.assignments, line)
			inAssignments = true
			continue
		}

		if isBlankorComment {
			pending = append(pending, line)
			if inAssignments {
				blocks = append(blocks, cur)
				cur = ifBlock{}
				inAssignments = false
			}
			continue
		}

		if !inAssignments {
			// Continuation matcher line.
			cur.matchers = append(cur.matchers, trimmed)
		}
	}

	if seenIf && len(cur.matchers) > 0 {
		blocks = append(blocks, cur)
	}
	return preamble, blocks, nil
}

// writeCategorizationRules serialises preamble and blocks back to a rules file.
func writeCategorizationRules(path string, preamble []string, blocks []ifBlock) error {
	var sb strings.Builder
	for _, line := range preamble {
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	for i, b := range blocks {
		if i > 0 && len(b.preComments) == 0 {
			sb.WriteByte('\n')
		}
		for _, line := range b.preComments {
			sb.WriteString(line)
			sb.WriteByte('\n')
		}
		sb.WriteString("if\n")
		for _, m := range b.matchers {
			sb.WriteString(m)
			sb.WriteByte('\n')
		}
		for _, a := range b.assignments {
			sb.WriteString(a)
			sb.WriteByte('\n')
		}
	}
	return os.WriteFile(path, []byte(sb.String()), 0o600)
}

// writeCategorizationRule appends or merges a new rule into the categorization
// rules file at path. If a block with identical assignments already exists, the
// matcher is appended to it; otherwise a new block is created.
func writeCategorizationRule(path, matcher, account, comment string) error {
	assignments := []string{"  account2 " + account}
	if comment != "" {
		assignments = append(assignments, "  comment  "+comment)
	}

	preamble, blocks, err := parseCategorizationRules(path)
	if err != nil {
		return err
	}

	if preamble == nil && blocks == nil {
		preamble = strings.Split(categorizationRulesHeader, "\n")
	}

	for i, b := range blocks {
		if slices.Equal(b.assignments, assignments) {
			blocks[i].matchers = append(blocks[i].matchers, matcher)
			return writeCategorizationRules(path, preamble, blocks)
		}
	}

	blocks = append(blocks, ifBlock{matchers: []string{matcher}, assignments: assignments})
	return writeCategorizationRules(path, preamble, blocks)
}

// ── fzf pickers ───────────────────────────────────────────────────────────────

// fzfPickDeclaredAccount presents accounts from accounts.journal and returns the
// user's selection. It re-prompts if the typed query is not a known account.
func fzfPickDeclaredAccount(ctx context.Context, accounts []string, matcher string) (string, error) {
	input := strings.Join(accounts, "\n")
	header := "Select an account from accounts.journal (type to filter)"
	for {
		result, err := fzfRun(ctx, []string{
			fzfPrintQuery,
			"--border-label= Pick target account ",
			"--input-label= Account ",
			"--list-label= Accounts ",
			"--header=" + header,
			"--ghost=expenses:food",
			`--preview=printf 'if\n%s\n  account2 %s\n' "$HLB_MATCHER" {}`,
			"--preview-window=bottom:5:wrap",
			"--preview-label= Rule preview ",
			"--preview-label-pos=4",
		}, input, "HLB_MATCHER="+matcher)
		if err != nil {
			return "", err
		}
		lines := strings.SplitN(result, "\n", 2)
		query := strings.TrimSpace(lines[0])
		if len(lines) >= 2 && strings.TrimSpace(lines[1]) != "" {
			return strings.TrimSpace(lines[1]), nil
		}
		if slices.Contains(accounts, query) {
			return query, nil
		}
		_, _ = color.New(color.FgYellow).
			Fprintf(os.Stderr, "Account %q not found in accounts.journal; add it there first, then retry.\n", query)
	}
}

// fzfPickCategorizationComment presents existing comments for reuse and lets the
// user type a new one. Returns an empty string if no comment is desired.
func fzfPickCategorizationComment(ctx context.Context, absSourceDir, matcher, account string) (string, error) {
	comments := collectCategorizationComments(filepath.Join(absSourceDir, "categorization.rules"))
	header := "Select an existing comment, type a new one, or Alt+Enter to skip."
	baseRule := `printf 'if\n%s\n  account2 %s\n' "$HLB_MATCHER" "$HLB_ACCOUNT"`
	// {} = focused item (single-quoted by fzf); {q} = current query (single-quoted by fzf).
	// Prefer the focused item; fall back to the typed query; show nothing if both empty.
	// Do NOT wrap {} or {q} in extra quotes — fzf already single-quotes them, so "{}"->"'val'"
	// which makes the shell print literal apostrophes.
	previewCmd := baseRule + `; C={}; [ -n "$C" ] || C={q}; [ -n "$C" ] && printf '  comment  %s\n' "$C"`
	result, err := fzfRun(ctx, []string{
		fzfPrintQuery,
		"--bind=enter:accept-or-print-query",
		"--bind=alt-enter:print-query",
		"--border-label= Add comment (optional) ",
		"--input-label= Comment ",
		"--list-label= Existing comments ",
		"--header=" + header,
		"--ghost=Alt+Enter to skip",
		"--preview=" + previewCmd,
		"--bind=start:refresh-preview",
		"--bind=change:refresh-preview",
		"--preview-window=bottom:6:wrap",
		"--preview-label= Rule preview ",
		"--preview-label-pos=4",
	}, strings.Join(comments, "\n"), "HLB_MATCHER="+matcher, "HLB_ACCOUNT="+account)
	if err != nil {
		return "", err
	}
	lines := strings.SplitN(result, "\n", 2)
	if len(lines) >= 2 && strings.TrimSpace(lines[1]) != "" {
		return strings.TrimSpace(lines[1]), nil
	}
	return strings.TrimSpace(lines[0]), nil
}

// collectCategorizationComments returns unique non-internal comment values from
// a categorization.rules file.
func collectCategorizationComments(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	var comments []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		after, ok := strings.CutPrefix(line, "comment")
		if !ok {
			continue
		}
		val := strings.TrimSpace(after)
		if val == "" || strings.HasPrefix(val, "__HLB_") {
			continue
		}
		if _, dup := seen[val]; !dup {
			seen[val] = struct{}{}
			comments = append(comments, val)
		}
	}
	return comments
}

// ── fzf runner ────────────────────────────────────────────────────────────────

// fzfRun runs fzf with the given args, piping input to its stdin, and returns
// the trimmed stdout.
//
// Exit code 1 (no match) returns the output buffer as-is, which is useful when
// --print-query is active. Exit code 130 (Ctrl-C) returns an error.
//
// Requires fzf ≥ 0.68.
func fzfRun(ctx context.Context, args []string, input string, env ...string) (string, error) {
	// A cohesive, modern color theme (Vague inspired)
	theme := []string{
		"fg:#cdcdcd", "bg:#141415", "hl:#7e98e8",
		"fg+:#c3c3d5", "bg+:#252530", "hl+:#7e98e8",
		"info:#9bb4bc", "prompt:#6e94b2", "pointer:#c48282",
		"marker:#7fa563", "spinner:#b4d4cf", "header:#cdcdcd",
		"border:#878787", "label:#606079",
		"list-border:#b4d4cf", "list-label:#9bb4bc",
		"input-border:#7fa563", "input-label:#b4d4cf",
		"header-border:#f3be7c", "header-label:#d8647e",
		"preview-border:#bb9dbd", "preview-label:#7e98e8",
	}

	baseArgs := []string{
		"--style=full:rounded",
		"--layout=reverse",
		"--height=80%",
		"--border=rounded",
		"--padding=1,0",
		"--margin=1",
		"--list-label-pos=4",
		"--input-label-pos=4",
		"--header-label-pos=4",
		"--color=" + strings.Join(theme, ","),
	}

	var buf bytes.Buffer
	cmd := exec.CommandContext(ctx, "fzf", slices.Concat(baseArgs, args)...)
	cmd.Stdin = strings.NewReader(input)
	cmd.Stdout = &buf
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(), env...)

	runErr := cmd.Run()
	output := strings.TrimRight(buf.String(), "\n")

	if runErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
			switch exitErr.ExitCode() {
			case 1:
				return output, nil
			case 130:
				return "", errors.New("categorize: cancelled by user")
			}
		}
		return "", runErr
	}
	return output, nil
}

// ── Filesystem helpers ─────────────────────────────────────────────────────────

// writeLines writes lines joined by newlines to path, creating or truncating it.
func writeLines(path string, lines []string) error {
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// shellEscape wraps s in single quotes, escaping embedded single quotes.
func shellEscape(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
