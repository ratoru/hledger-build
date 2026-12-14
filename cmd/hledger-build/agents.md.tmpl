# AGENTS.md

This is a personal finance ledger in plain text, managed with
[hledger](https://hledger.org) 2 and
[hledger-build](https://github.com/ratoru/hledger-build). Bank statements
(CSV files) are converted into journal entries by hledger, using rules files.
hledger-build runs the conversion and generates reports.

Run all commands from the directory containing this file.

## Ground rules

- This is private financial data. Don't send it to other services or include
  it in web searches.
- Never edit files under `raw/` (the original statements) or any generated
  file (listed below). To change the result, change the rules or hand-written
  journals and rebuild.
- Ask before changing anything in `sources/_manual/` or `main.journal`, and
  before creating new accounts.
- Don't commit or push. The user reviews and commits your changes.
- Report what you changed and why, and anything you weren't sure about.

## Layout

You may edit:

| File | Purpose |
| --- | --- |
| `sources/<source>/categorization.rules` | Rules assigning accounts to transactions. **Categorization work goes here.** |
| `sources/<source>/main.rules` | How to read the source's CSV (fields, date format, its account, defaults), and its Cleaning section. **Cleaning work goes in the Cleaning section.** |
| `accounts.journal` | The chart of accounts. Every account used must be declared here. |
| `sources/_manual/<year>/*.journal` | Hand-written entries: opening balances, payslips, valuations, budgets. Ask first. |
| `main.journal` | The entry point that includes everything. Ask first. |

Generated, never edit: `sources/<source>/cleaned/`, `sources/<source>/journal/`,
`sources/imports.journal`, `reports/`, `.build/`.

A source is a directory under `sources/` with a `raw/` directory, eg
`sources/mybank/checking`. Its CSV files are in `raw/<year>/`; if it has a
`preprocess` script, hledger reads the cleaned copies in `cleaned/<year>/`. If
it has a `convert` script, that script converts its files instead of hledger
and its rules (ask the user before adding either script). Rules can do more
than they seem to: one transaction spread over several consecutive CSV rows,
such as the two sides of a trade or a currency exchange, is joined into one by
the `merge` rule (search the manual for `^   merge`), so it needs no script.

## Commands

| Command | Does |
| --- | --- |
| `hledger-build` | Converts changed CSVs and rebuilds the reports. |
| `hledger-build check` | Validates everything strictly: undeclared accounts, balance assertions, investment lots. |
| `hledger-build unknown` | Lists uncategorized transactions with their CSV records (`--json`, `--source S`, `--year Y`). |
| `hledger-build status` | What the next build would rebuild, without running it. |
| `hledger-build metrics` | Savings rate, spending, net worth, runway, uncategorized share per year; `--year Y` for the months of one year; `--format json` to read the figures. |
| `hledger -f main.journal accounts --declared` | The accounts you may use. |
| `hledger -f main.journal tx [QUERY]` | One line per transaction: the quickest way to scan them. |
| `hledger -f main.journal descriptions` | Every distinct description, eg to find ones that need cleaning. |
| `hledger -f main.journal <command>` | Any hledger report, eg `balance`, `register`, `incomestatement`. Add `-O csv` or `-O json` for machine-readable output. |

`hledger-build categorize` is an interactive (fzf) tool for humans; don't use it.

The hledger manual for the installed version is available offline. With any
topic, `hledger help manual` prints the whole manual, so search it with grep:

```
hledger help manual csv | grep -n -A30 '^   Matchers'
```

## Categorizing transactions

Transactions that no rule matches go to `expenses:unknown`. Your job is to
write rules that send them to the right accounts.

1. Run `git status`. If there are uncommitted changes, mention them to the
   user, since they will show up in the diff in step 4. (Rebuilding also
   changes generated files that may be tracked in git, like `reports/` and
   `journal/`; that's expected. Your own edits should only be in rules files.)
2. Run `hledger-build unknown`. It groups the uncategorized transactions by
   source, most frequent payee first, and shows each one's CSV record and the
   `categorization.rules` file its rules belong in.
3. Add rules to that file (format below).
4. Verify:
   - `hledger-build` rebuilds.
   - `hledger-build check` must pass. If it reports an undeclared account,
     you used an account that isn't in `accounts.journal`.
   - `git diff -- 'reports/*-all.journal'` shows every transaction whose
     account changed. Check that each change is one you intended: a pattern
     that is too broad shows up here as already-categorized transactions
     moving.
   - `hledger-build unknown` shows what is left.
5. Repeat, then summarize for the user: the rules you added, how many
   transactions they categorized, and what you left for them to decide.

### Rule format

The account names below are placeholders: use the ones this project
declares.

```
if %description \bSPOTIFY\b
  account2 expenses:entertainment:subscriptions
  comment  subscription:

if
%description \bSAFEWAY\b
%description \bTRADER JOE
  account2 expenses:food:groceries
```

- `account2` is the account for the other side of the bank transaction (the
  expense, income or transfer account). `comment` adds tags, eg `trip:paris`;
  tags don't need to be declared.
- A pattern is a case-insensitive POSIX extended regular expression. Only
  `\b \B \< \>` are supported beyond POSIX: no `\d`, `\s` or lookarounds; use
  `[0-9]` and `[[:space:]]`. Escape regex characters that appear in payee
  names with a backslash, eg `UBER \*EATS`, `NETFLIX\.COM`, `AT\&T`.
- `%name pattern` matches one field; field names are on the `fields` line of
  the source's `main.rules`. A pattern without `%name` matches the whole
  record: the values joined by commas, as `hledger-build unknown` shows them.
  Prefer `%description` patterns, so a payee name doesn't accidentally match
  a date or an amount.
- Several pattern lines under one `if` match if any of them matches. A line
  starting with `&` must also match, eg `& %amount ^-` for money going out.
- When several rules match a transaction, the last one in the file wins.
  Before adding a rule, look for an existing one with the same account and add
  your pattern to it instead. Leave existing patterns as they are, even ones
  that match the whole record, unless the user asks you to tidy them.
- Use only accounts declared in `accounts.journal`. If none fits, propose a
  new one to the user rather than adding it yourself.

### When to ask instead of guess

- The payee doesn't tell you the category: Amazon, PayPal, Venmo, Zelle,
  checks, ATM withdrawals, generic card processors.
- Money moving between the user's own accounts (transfers, credit card
  payments, savings). It's not an expense. If the other account is also
  imported as a source, both sides should go to a shared intermediate account
  like `assets:transfers:checking-savings`, or the transfer is counted twice;
  otherwise it can go straight to the other account. Confirm which account it
  is with the user.
- Large or unusual amounts, refunds, and anything that might be income.
- Possible duplicate charges (same payee and amount, close together):
  categorize them, but point them out.

Batch these questions instead of asking one at a time.

## Cleaning transactions

Cleaning makes the journal readable: payee names a person recognizes, without
card-processor prefixes, store numbers or reference codes. It changes
descriptions (and comments), never dates, amounts or accounts.

1. Find descriptions worth cleaning: `hledger -f main.journal descriptions`.
2. Add rules to the Cleaning section of the source's `main.rules`, above the
   `include categorization.rules` line.
3. Verify as for categorizing: `hledger-build` rebuilds, `hledger-build check`
   passes, and `git diff -- 'reports/*-all.journal'` shows only the
   descriptions you meant to change.

```
# Title case for every description, without a trailing ".COM"
description %{capitalize(replace(%description, "\.COM$", ""))}

# Keep part of a description: "SQ *BLUE BOTTLE COFFEE #1234" → "Blue Bottle Coffee"
if %description ^SQ \*(.*) #[0-9]+$
  description %{capitalize(\1)}
```

- Functions: `upper`, `lower`, `capitalize`, `trim`, `replace`, `substr`,
  `concat`, `join`, `default`. They nest, eg `capitalize(trim(%description))`;
  don't put `%{...}` inside `%{...}`. `replace` takes a double-quoted,
  case-insensitive regex. Details: search the manual (see Commands) for `^   Functions`.
- `if` patterns always match the original CSV values, not cleaned ones. So
  cleaning never changes which categorization rule matches, and categorization
  patterns must be written against the original values, as
  `hledger-build unknown` shows them.
- When several rules set the description, the last one wins.
- Do it with rules, not a `preprocess` script. A script is only for input
  rules can't read at all (eg a PDF or a malformed export); ask the user
  before adding one.

## Reviewing finances

Reviews are read-only: don't edit any file.

Start with `hledger-build unknown`. If transactions are uncategorized, say so,
because they make the category figures incomplete. Also say when the latest
month is only partly covered.

Useful queries (add `-O csv` to read them more easily; `--cost` converts
foreign-currency amounts to what they cost):

| Question | Command |
| --- | --- |
| Income, spending, savings per month | `hledger -f main.journal incomestatement -M -p 2026 --cost` |
| Spending by category per month | `hledger -f main.journal balance type:X --depth 2 -M -p 2026 --cost` |
| Year over year by category | `hledger -f main.journal balance type:X --depth 2 -Y --cost` |
| Monthly average by category | `hledger -f main.journal balance type:X --depth 2 -M -A -p 2026 --cost` |
| Net worth over time, investments at market value | `hledger -f main.journal balancesheet -M -p 2026 --market --infer-market-prices` |
| Savings rate, runway, FIRE number | `hledger-build metrics` (per year), `hledger-build metrics --year 2026` (per month) |
| Large expenses | `hledger -f main.journal register type:X 'amt:>200' -p 2026` |
| Search every field (description, comment, tags, account) | `hledger -f main.journal tx ::coffee -p 2026` |
| Payments to one payee | `hledger -f main.journal register type:X desc:netflix` |
| Tagged transactions, eg subscriptions | `hledger -f main.journal register tag:subscription` |
| Investments | `hledger -f main.journal holdings` |

Periods can be `2026`, `2026-03`, `2026q1`, `lastmonth`, `thisyear`, or
ranges like `2025-07..2026-07`.

When reporting:

- Lead with what changed and by how much, comparing like periods (this month
  vs the same month last year, or vs the 12-month average).
- Point out new or growing recurring payments, possible duplicate charges,
  unusual transactions, and categories trending up.
- Give the numbers and periods you used, so the user can check them.
- Describe what the data shows; leave financial decisions to the user.
