package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

const defaultToml = `# hledger-build.toml
# Everything below is optional. An empty file works
# if your directory layout follows conventions.

# --- Override discovered year range ---
# first_year = 2014           # Default: earliest year found in raw/{year}/ dirs
# current_year = 2026         # Default: latest year found in raw/{year}/ dirs

# --- Optional settings (showing defaults) ---
# hledger_binary = "hledger"
# main_journal = "main.journal"
# jobs = 0                    # 0 = runtime.NumCPU()
# checks = []                 # extra hledger checks, eg ["ordereddates", "recentassertions"]

# --- Optional directory name overrides (showing defaults) ---
# [directories]
# sources = "sources"
# reports = "reports"
# raw = "raw"
# cleaned = "cleaned"
# journal = "journal"
# build = ".build"
# prices = "prices"
# manual = "_manual"

# --- Reports ---
# Everything is generated from main.journal into reports/. Open
# reports/index.html to browse them.
#
# Each dashboard is one HTML page made by 'hledger run'. A section is an
# hledger command line without the leading "hledger"; add --chart to draw it.
# Year dashboards ({year}.html) get -p {year} automatically.
#
# [reports.year]
# enabled  = true
# sections = [
#   ["incomestatement", "--monthly", "--row-total", "--cost", "--chart=net"],
#   ["balance", "type:X", "not:expenses:taxes", "--monthly", "--row-total", "--depth", "2", "--sort-amount", "--cost", "--chart"],
#   ["balance", "type:X", "not:expenses:taxes", "--depth", "2", "--sort-amount", "--cost", "--chart"],
#   ["balancesheet", "--monthly", "--market", "--infer-market-prices", "--chart=net"],
#   ["cashflow", "--monthly", "--chart=net"],
#   ["holdings", "--chart"],
#   ["transactions", "unknown"],
# ]
#
# [reports.overview]           # overview.html, across all years
# enabled  = true
# sections = [
#   ["balancesheet", "--quarterly", "--market", "--infer-market-prices", "--chart=net"],
#   ["incomestatement", "--yearly", "--cost", "--chart=net"],
#   ["balance", "type:X", "not:expenses:taxes", "--yearly", "--depth", "2", "--sort-amount", "--cost", "--chart"],
#   ["holdings", "--chart"],
# ]
# A section can be any hledger report, eg investment returns (IRR and TWR) for
# a pension valued against equity:unrealized_pnl (see the investments guide):
#   ["roi", "--investment", "acct:assets:pension", "--pnl", "acct:equity:unrealized_pnl", "-Y"],
#
# Plain-text journals per year, handy for reviewing changes with git diff:
# [reports.transactions]       # {year}-all.journal
# args = ["print"]
# [reports.unknown]            # {year}-unknown.journal
# args = ["print", "unknown"]
#
# Budget vs actual, added to the year dashboard. Enable it once you have
# periodic transaction rules ("~ monthly ...") in your _manual journals.
# [reports.budget]
# enabled = false
# args    = ["balance", "--budget", "--no-elide", "--cost", "type:X"]
#
# Financial metrics, per year (metrics.html) and per month ({year}-metrics.html):
# daily spending, savings rate, net worth, runway, FIRE number. Set your age
# (this year's) to unlock the wealth ratio.
# [reports.metrics]
# enabled     = true
# fire_factor = 25          # FIRE multiplier (default 25 = 4% rule)
# age         = 0           # Your age this year, for the wealth ratio (0 = skip)
# currency    = ""          # eg "USD" to express everything in USD (default: the main commodity)
# [reports.metrics.accounts]
# exclude_expenses = ["expenses:taxes"]           # pay deductions, excluded from daily avg
# exclude_revenue  = ["revenue:gift", "type:G"]   # windfalls and capital gains
# cash_assets      = "type:C"                     # accounts to count for cash runway

# --- Custom Reports ---
# A custom report runs a command and saves its output in reports/ (or, with
# a leading "./", anywhere in the project). It is rebuilt whenever your data
# changes. For an hledger report, adding a section to a dashboard is usually
# simpler; a custom report is for other programs, or a plain-text file.
# If main.journal includes the output (a generated journal, eg mortgage
# interest), it is built before every other report.
#
# [[custom_reports]]
# name   = "mortgage-interest"
# output = "mortgage-interest.journal"
# script = "./mortgage-interest.sh"   # "hledger" means the hledger binary
# args   = []
`

// agentsMD is AGENTS.md: instructions for AI coding agents working in the project.
//
//go:embed agents.md.tmpl
var agentsMD string

// accountsJournal is the content of accounts.journal written at the project root.
const accountsJournal = `; accounts.journal – account declarations.
; Docs: https://hledger.org/hledger.html#account-directive
;
; These directives declare your chart of accounts. They enable:
;   - balancesheet, incomestatement, cashflow reports (via type: tags)
;   - consistent display order in all reports
;   - strict-mode validation (-s/--strict) to catch mis-spelled account names
;
; main.journal includes this file.
; Subaccounts inherit their parent's type, so you only need type: on parents.
;
; Adjust account names to match your setup and add subaccounts as needed.

; -- Account types ------------------------------------------------------------

account assets             ; type: A
account liabilities        ; type: L
account equity             ; type: E
account revenue            ; type: R
account expenses           ; type: X

; -- Subtypes -----------------------------------------------------------------

; Cash: liquid assets used by the cashflow report
account assets:cash                 ; type: C
account assets:cash:venmo
account assets:cash:wallet

account assets:mybank:checking      ; type: C

; Money owed to me
account assets:receivables
account assets:investments:taxable:fidelity
account assets:investments:retirement:401k

account liabilities:credit-cards:chase
; Money you owe others
account liabilities:payables

account equity:opening balances
account equity:adjustments

account revenue:salary
account revenue:investments:dividends
; Gain (G): hledger posts the capital gains it calculates for lot sales here.
account revenue:investments:capital-gains   ; type: G
account revenue:gifts
account revenue:rewards

; -- EXPENSES --
; Use a tag for subscriptions
account expenses:unknown
account expenses:misc

; --- Housing & Utilities ---
account expenses:housing:rent
account expenses:housing:maintenance
account expenses:housing:utilities:electricity
account expenses:housing:utilities:gas
account expenses:housing:utilities:water
account expenses:housing:utilities:internet

; --- Food & Consumables ---
account expenses:food:groceries
account expenses:food:dining:restaurants
account expenses:food:dining:takeout

; --- Transportation ---
account expenses:transportation:car
account expenses:transportation:public
account expenses:transportation:rideshare
account expenses:transportation:other

; --- Health & Protection ---
account expenses:health
account expenses:insurance:health
account expenses:insurance:renters

; --- Discretionary & Lifestyle ---
account expenses:personal:clothing:everyday
; Suits, heavy winter gear, running shoes
account expenses:personal:clothing:specialty
; Haircuts, toiletries
account expenses:personal:grooming
account expenses:personal:tech
account expenses:personal:gifts

account expenses:entertainment:hobbies
account expenses:entertainment:events
account expenses:entertainment:nightlife

account expenses:work

; --- Travel ---
; Keeps vacation spending from ruining your daily food/transit averages.
; Use tags like trip:2026-hawaii on the transactions instead of making an account for the trip
account expenses:travel:transit:flights
; Ubers/trains while on vacation
account expenses:travel:transit:local
account expenses:travel:lodging
account expenses:travel:food
account expenses:travel:experiences

; --- Taxes, Fees & Obligations ---
account expenses:taxes:us:income:federal
account expenses:taxes:us:income:state
account expenses:fees:financial:bank
account expenses:fees:financial:credit-card
`

// commoditiesJournal is the content of commodities.journal written at the project root.
const commoditiesJournal = `; commodities.journal – commodity format declarations.
; Docs: https://hledger.org/hledger.html#commodity-directive
;
; These directives tell hledger the canonical display format for each commodity.
; main.journal includes this file, so formatting is consistent everywhere.
;
; Adjust the format and add more commodities or assets as needed.

; US Dollar — two decimal places, comma thousands separator
commodity 1,000.00 USD

; Uncomment and adjust for other currencies or assets you track:
; commodity £1_000.00
; commodity 1.000,00 EUR

; Stocks and funds: the lots tag turns on lot tracking, so hledger records
; each purchase's cost basis and calculates capital gains when you sell.
; See docs/guides/Track investments.md.
; commodity 1.000 VTI  ; lots: FIFO
`

// exampleRules is the hledger CSV rules file written to sources/mybank/checking/.
const exampleRules = `# main.rules – hledger CSV import rules for MyBank checking account.
# Documentation: https://hledger.org/hledger.html#csv-format

# ── CSV format ────────────────────────────────────────────────────────────────

# Skip the header row (the first line of the CSV export).
skip 1

# Map the three CSV columns to hledger field names by position (1-based).
# Whenever you use one of the special hledger field names, it assigns the CSV 
# value in this position to that hledger field.
# Adjust these to match your bank's actual column order and headers.
fields date, description, amount

# Date format used by this bank's CSV export.
date-format %Y-%m-%d
decimal-mark .

# ── Accounts ──────────────────────────────────────────────────────────────────

# account1 is the hledger account that holds these funds (the imported account).
account1 assets:mybank:checking

# Default counterpart account for transactions that don't match any rule below.
# These land in expenses:unknown for manual review.
account2 expenses:unknown

# Base Currency
currency USD

# ── Cleaning ──────────────────────────────────────────────────────────────────
# Rules can tidy up the CSV's values before they become journal entries, eg
# readable payee names. Matchers always see the original CSV values, so
# cleaning doesn't change which categorization rules match.
#
# Every description in title case, without a trailing ".COM"
# ("NETFLIX.COM" → "Netflix"). Functions nest; replace takes a regex:
# description %{capitalize(replace(%description, "\.COM$", ""))}
#
# Keep part of a description with an if rule's match group
# ("SQ *BLUE BOTTLE COFFEE #1234" → "Blue Bottle Coffee"):
# if %description ^SQ \*(.*) #[0-9]+$
#   description %{capitalize(\1)}
#
# Functions: upper, lower, capitalize, trim, replace, substr, concat, join,
# default, abs, negate. See 'hledger help manual csv' (search "Functions").

# ── Categorization ────────────────────────────────────────────────────────────
# The rules that assign accounts to transactions live in categorization.rules.
# It is included last, so its rules override the defaults above.
include categorization.rules
`

// categorizationRulesHeader starts every categorization.rules file.
const categorizationRulesHeader = `# categorization.rules – assigns accounts to this source's transactions.
# main.rules includes this file last. 'hledger-build unknown'
# lists the transactions that still need a rule.
#
# Each if rule's pattern is a case-insensitive regex (POSIX extended, plus
# word boundaries \b \B \< \>), matched against the whole CSV record: its
# values joined by commas. Use %FIELDNAME to match one field instead. When
# several rules match, the last one wins.
#   if %description ^spotify
#     account2 expenses:entertainment
#     comment  subscription:
`

// exampleCategorizationRules is the sample source's categorization.rules.
const exampleCategorizationRules = categorizationRulesHeader + `
if PAYROLL
  account2 revenue:salary

if
safeway
walmart
target
  account2 expenses:food:groceries
`

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "init",
		Short:        "Scaffold a new hledger-build project in the current directory",
		RunE:         func(cmd *cobra.Command, args []string) error { return runInit(cmd.Context()) },
		SilenceUsage: true,
	}
}

func runInit(ctx context.Context) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	tomlPath := filepath.Join(cwd, "hledger-build.toml")
	if _, err := os.Stat(tomlPath); err == nil {
		return errors.New("hledger-build.toml already exists; aborting to avoid overwriting")
	}

	year := time.Now().Year()
	yearStr := strconv.Itoa(year)

	// Create standard directories.
	dirs := []string{
		filepath.Join(cwd, "sources", "mybank", "checking", "raw", yearStr),
		filepath.Join(cwd, "sources", "_manual", yearStr),
		filepath.Join(cwd, "reports"),
		filepath.Join(cwd, ".build"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return fmt.Errorf("creating directory %s: %w", d, err)
		}
		fmt.Printf("created  %s/\n", relOrAbs(cwd, d))
	}

	// Write hledger-build.toml with commented defaults.
	if err := os.WriteFile(tomlPath, []byte(defaultToml), 0o600); err != nil {
		return fmt.Errorf("writing hledger-build.toml: %w", err)
	}
	fmt.Println("created  hledger-build.toml")

	// Write commodities.journal — shared commodity format declarations included
	// by every year journal to ensure consistent amount formatting.
	commoditiesPath := filepath.Join(cwd, "commodities.journal")
	if _, err := os.Stat(commoditiesPath); os.IsNotExist(err) {
		if err := os.WriteFile(commoditiesPath, []byte(commoditiesJournal), 0o600); err != nil {
			return fmt.Errorf("writing commodities.journal: %w", err)
		}
		fmt.Println("created  commodities.journal")
	}

	// Write accounts.journal — chart of accounts with type declarations that
	// enable balancesheet, incomestatement, and cashflow reports.
	accountsPath := filepath.Join(cwd, "accounts.journal")
	if _, err := os.Stat(accountsPath); os.IsNotExist(err) {
		if err := os.WriteFile(accountsPath, []byte(accountsJournal), 0o600); err != nil {
			return fmt.Errorf("writing accounts.journal: %w", err)
		}
		fmt.Println("created  accounts.journal")
	}

	// Write a sample CSV file with two transactions so "hledger-build run"
	// works out of the box and new users can see a real pipeline in action.
	csvPath := filepath.Join(cwd, "sources", "mybank", "checking", "raw", yearStr, "transactions.csv")
	if err := os.WriteFile(csvPath, []byte(exampleCSVContent(year)), 0o600); err != nil {
		return fmt.Errorf("writing example CSV: %w", err)
	}
	fmt.Printf("created  sources/mybank/checking/raw/%s/transactions.csv\n", yearStr)

	// Write opening.journal in the _manual directory for initial account balances.
	openingPath := filepath.Join(cwd, "sources", "_manual", yearStr, "opening.journal")
	if err := os.WriteFile(openingPath, []byte(openingJournalContent(year)), 0o600); err != nil {
		return fmt.Errorf("writing opening.journal: %w", err)
	}
	fmt.Printf("created  sources/_manual/%s/opening.journal\n", yearStr)

	// Write budget.journal — periodic transaction rules for the budget report.
	budgetPath := filepath.Join(cwd, "sources", "_manual", yearStr, "budget.journal")
	if err := os.WriteFile(budgetPath, []byte(manualBudgetContent(year)), 0o600); err != nil {
		return fmt.Errorf("writing budget.journal: %w", err)
	}
	fmt.Printf("created  sources/_manual/%s/budget.journal\n", yearStr)

	// Write valuations.journal — end-of-year investment valuation entries.
	valuationsPath := filepath.Join(cwd, "sources", "_manual", yearStr, "valuations.journal")
	if err := os.WriteFile(valuationsPath, []byte(manualValuationsContent(year)), 0o600); err != nil {
		return fmt.Errorf("writing valuations.journal: %w", err)
	}
	fmt.Printf("created  sources/_manual/%s/valuations.journal\n", yearStr)

	// Write the hledger CSV rules file that maps CSV columns to accounts.
	rulesPath := filepath.Join(cwd, "sources", "mybank", "checking", "main.rules")
	if err := os.WriteFile(rulesPath, []byte(exampleRules), 0o600); err != nil {
		return fmt.Errorf("writing main.rules: %w", err)
	}
	fmt.Println("created  sources/mybank/checking/main.rules")

	categorizationPath := filepath.Join(cwd, "sources", "mybank", "checking", "categorization.rules")
	if err := os.WriteFile(categorizationPath, []byte(exampleCategorizationRules), 0o600); err != nil {
		return fmt.Errorf("writing categorization.rules: %w", err)
	}
	fmt.Println("created  sources/mybank/checking/categorization.rules")

	// Write main.journal — the single entry point for hledger and hledger-build.
	mainJournalPath := filepath.Join(cwd, "main.journal")
	if _, err := os.Stat(mainJournalPath); os.IsNotExist(err) {
		if err := os.WriteFile(mainJournalPath, []byte(mainJournalContent), 0o600); err != nil {
			return fmt.Errorf("writing main.journal: %w", err)
		}
		fmt.Println("created  main.journal")
	}

	// Write AGENTS.md — how AI coding agents should work with the project.
	agentsPath := filepath.Join(cwd, "AGENTS.md")
	if _, err := os.Stat(agentsPath); os.IsNotExist(err) {
		if err := os.WriteFile(agentsPath, []byte(agentsMD), 0o600); err != nil {
			return fmt.Errorf("writing AGENTS.md: %w", err)
		}
		fmt.Println("created  AGENTS.md")
	}

	// Append .build/ to .gitignore if not already present.
	gitignorePath := filepath.Join(cwd, ".gitignore")
	if err := appendIfAbsent(
		gitignorePath,
		"# hledger-build dependencies\n.build/\n/hledger-build\n.DS_Store",
	); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not update .gitignore: %v\n", err)
	} else {
		fmt.Println("updated  .gitignore")
	}

	// Check for hledger in PATH and that it meets the minimum version.
	if err := checkHledgerVersion(ctx, "hledger"); err != nil {
		_, _ = color.New(color.FgYellow).Fprintf(os.Stderr, "\nwarning: %v\n", err)
	}

	_, _ = color.New(color.FgGreen, color.Bold).Println("\nProject initialised. Next steps:")
	fmt.Println("  1. Run: hledger-build run")
	fmt.Println("  2. Open reports/index.html in your browser")
	fmt.Println("  3. Replace the sample data with your real bank statements")
	fmt.Println("  4. Update sources/mybank/checking/main.rules to match your CSV columns")
	return nil
}

// exampleCSVContent returns three sample transactions for the given year.
// The descriptions are chosen to trigger classification rules in main.rules.
func exampleCSVContent(year int) string {
	return fmt.Sprintf(
		"Date,Description,Amount\n"+
			"%d-01-15,ACME CORP PAYROLL,3200.00\n"+
			"%d-01-16,SUBWAY,-20.01\n"+
			"%d-02-03,CORNER GROCERY STORE,-52.40\n",
		year, year, year,
	)
}

// openingJournalContent returns a sample opening-balances journal entry.
// It lives in sources/_manual/{year}/, which main.journal includes.
func openingJournalContent(year int) string {
	return fmt.Sprintf(
		"; opening.journal – initial account balances as of %d-01-01.\n"+
			";\n"+
			"; Record the real balances of every account on the day you start tracking.\n"+
			"; Use = for balance assertions (hledger verifies the running total matches)\n"+
			"; or plain amounts if you prefer not to assert.\n"+
			"\n"+
			"%d-01-01 opening balances\n"+
			"    assets:mybank:checking           = USD 1000.00\n"+
			"    assets:cash                      =  USD 200.00\n"+
			"    equity:opening balances\n",
		year, year,
	)
}

// manualBudgetContent returns the content of sources/_manual/{year}/budget.journal.
// Users add periodic transaction rules here to drive the budget report.
func manualBudgetContent(year int) string {
	return fmt.Sprintf(
		"; Budget rules for %d\n"+
			"\n"+
			"; ~ monthly in %d\n"+
			";  (expenses:food)       $500",
		year, year,
	)
}

// manualValuationsContent returns the content of sources/_manual/{year}/valuations.journal.
// Users uncomment and update the entries with actual end-of-year market values.
func manualValuationsContent(year int) string {
	return fmt.Sprintf(
		"; Valuation entries for %d.\n"+
			"; Uncomment and update with actual end-of-year market values.\n"+
			"\n"+
			"; %d-12-31 pension valuation\n"+
			";     assets:pension:vanguard        = $1087.50\n"+
			";     equity:unrealized_pnl\n",
		year, year,
	)
}

// mainJournalContent is main.journal: the one journal that hledger-build's
// reports, and your own hledger queries, read.
const mainJournalContent = `; main.journal – the hledger entry point for all years.
;
; hledger-build builds every report from this file, and it is the file to
; point hledger at for your own queries, eg:
;   hledger -f main.journal balancesheet
;   hledger -f main.journal incomestatement -p 2026
; Tip: set LEDGER_FILE to this file's path, then you can leave out -f.

include commodities.journal
include accounts.journal

; Hand-written entries: opening balances, payslips, valuations, budgets.
include sources/_manual/*/*.journal

; Market prices, eg fetched with 'hledger get --prices' (see the prices guide).
; Uncomment once prices/ contains at least one .prices file:
; include prices/*.prices

; Generated by hledger-build: every journal converted from your CSV files.
include sources/imports.journal
`

// appendIfAbsent appends line to the file at path only when not already present.
func appendIfAbsent(path, line string) (err error) {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for existing := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(existing) == line {
			return nil // already present
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	_, err = fmt.Fprintln(f, line)
	return err
}
