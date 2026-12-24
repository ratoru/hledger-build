# AGENTS.md

This is a personal finance ledger in plain text, managed with
[hledger](https://hledger.org) 2 and
[hledger-build](https://github.com/ratoru/hledger-build). hledger converts bank
statements into journal entries using rules files; hledger-build runs the
conversion and generates reports. Run all commands from this file's directory.

## Ground rules

- This is private financial data. Don't send it to other services or include
  it in web searches.
- Never edit files under `raw/` (the original statements) or generated files.
  To change a result, change the rules or hand-written journals and rebuild.
- Ask before editing `sources/_manual/` or `main.journal`, creating accounts, or
  adding a `preprocess` or `convert` script.
- Don't commit or push. The user reviews and commits your changes.
- If you're asked a question, answer it without editing anything.

## Look commands up, don't guess

hledger has a report for most questions. Its manual is offline and matches the
installed version, so rely on it rather than on memory:

- `hledger help commands` lists the commands.
- `hledger COMMAND --help` prints a command's options, then its whole manual
  section (the part to read if the output is long). **Read it before you first use a command**, including any part about
  your situation (eg "Using roi with lots"). A wrong option often gives a
  believable wrong number instead of an error.
- `hledger help manual | grep -i WORD` finds a topic; `hledger help manual csv`
  prints the whole manual, to search for rules syntax, queries or periods.
- `hledger-build --help` lists its commands. Most useful to you: `unknown`,
  `check`, `coverage` (is any data missing?) and `metrics` (savings rate, net
  worth, runway).

Query the ledger with `hledger -n -f main.journal COMMAND`; `-n` ignores the
user's own hledger settings, as the reports do. For output to parse, add
`-O json` or `-O csv` to hledger, or use `--json` with `hledger-build unknown` and
`coverage`, or `--format json` with `hledger-build metrics`.

## Layout

| Path | Purpose |
| --- | --- |
| `main.journal` | The entry point: includes everything else |
| `accounts.journal`, `commodities.journal` | Declarations. Every account and currency used must be declared |
| `sources/_manual/<year>/` | Hand-written entries: opening balances, payslips, valuations, budgets |
| `prices/` | Market prices, if any |
| `sources/<source>/raw/<year>/` | Original statements |
| `sources/<source>/main.rules` | How to read the source's files, and a Cleaning section for descriptions |
| `sources/<source>/categorization.rules` | Which account each transaction belongs to |
| `hledger-build.toml` | Settings, including the reports' hledger options: a tested starting point for your own queries |

Generated: `sources/<source>/cleaned/` and `journal/`, `sources/imports.journal`,
`reports/`, `.build/`.

## Changing rules

1. Run `git status` and mention any uncommitted changes, since they will be mixed
   with yours in the diff.
2. Find the work. `hledger-build unknown` lists uncategorized transactions, most
   frequent payee first, with the CSV record that rules match against and the
   file to add rules to. `hledger -n -f main.journal descriptions` lists the
   descriptions, to find ones worth cleaning.
   Do one kind of change at a time: renaming payees touches so many transactions
   that it hides category changes in the diff.
3. Edit the rules, using accounts that are already declared. For cleaning, start
   from the commented examples in `main.rules`. For categorizing:

   ```
   if
   %description \bSAFEWAY\b
   %description \bTRADER JOE
     account2 expenses:food:groceries
   ```

4. Verify:
   - `hledger-build` rebuilds, then `hledger-build check` must pass.
   - `git diff -- 'reports/*-all.journal'` shows every transaction that changed.
     Check that you meant each one: a pattern that is too broad shows up as
     already-categorized transactions moving.
5. Summarize what you changed, what is left, and what you weren't sure about.

Things to know about rules:

- The last matching rule wins. Prefer adding a pattern to an existing rule for the
  same account, unless a later rule matches too: then add yours below that one.
- For an exception, such as one Venmo payment, add conditions with `&` until only
  that transaction matches, and say why in a comment. Copy the values as
  `hledger-build unknown` or the file in `raw/` shows them, and put the rule at the
  end of `categorization.rules`, so that it wins:

  ```
  # One-off: birthday present
  if %description \bVENMO\b
  & %date ^5/14/2026$
  & %amount ^-60\.00$
    account2 expenses:gifts
  ```

- Match `%description` rather than the whole record, so that a payee name can't
  match a date or an amount.
- Patterns are POSIX regular expressions: no `\d`, `\s` or lookarounds. Escape
  special characters in payee names, eg `UBER \*EATS`.
- Patterns match the original values, not cleaned descriptions.
- Clean descriptions with rules (they have functions such as `replace` and
  `capitalize`), above the `include categorization.rules` line. Cleaning never
  changes dates, amounts or accounts.

Ask the user, in one batch, about:

- Payees that don't reveal what was bought, such as Amazon, PayPal, Apple or a
  check, or whose name could mean two things.
- Transactions that fit no declared account. Leave them uncategorized and propose
  an account, rather than using a broader one.
- Transfers between the user's own accounts, including credit card payments. They
  aren't expenses. If both accounts are imported, send both sides to one shared
  account, eg `assets:transfers:checking-savings`, or they are counted twice.
- Large, unusual, or possibly duplicate charges, and possible income.

A refund goes to the same account as the purchase, if you can tell which it was.

## Answering questions about the finances

Check the data first, and say if it limits your answer:

- `hledger-build coverage` shows the dates each source's statements cover, gaps,
  skipped or overlapping statements, and how old market prices are. A missing
  statement looks like a month without spending, so relate what it shows to the
  period you were asked about. A gap may also be an account that was rarely used:
  compare it with that source's other months, and ask if it matters.
- `hledger-build unknown` shows what isn't categorized yet.
- A month or year that isn't over looks frugal too.
- Entries can be dated in the future (`hledger stats` shows the last date), and
  reports include them. If so, say so and give the figure as of today too.

These mistakes give believable wrong numbers:

- **End dates are exclusive:** the end of 2026 is `-e 2027-01-01`.
- **Balances:** with a start date (`-p 2026`), `balance` shows the change during
  the period. For what an account holds, use `balancesheet` or add `-H`.
- **Several currencies or investments:** amounts aren't converted unless you ask.
  Use `--cost` for spending and income, `--market` for balances.
- **Signs:** income is negative in `balance` and `register`, and positive in
  `incomestatement`.
- **Investment returns:** `roi --pnl` must name the gains account, eg
  `acct:revenue:gains`; `type:G` is accepted but gives a wrong return. For
  holdings tracked in lots, add `--value=then`. Report both
  IRR (what the user's money earned) and TWR (how the investment itself did).
- **`holdings` with a start date** shows gains during that period, not since
  purchase. It uses the latest price on file, however old (see `coverage`).

Then:

- Check important figures a second way, eg against the transactions behind them.
- Compare like periods: a month with the same month last year, or an average.
- Give the numbers, periods and commands you used, so the user can check them.
- Say what the data shows, and leave financial decisions to the user.

## Messages from hledger-build

Errors make the exit code nonzero; warnings, on stderr, don't, so read them. Tell
the user about these, since only they can change the original files:

- `... is not converted`: a statement in the wrong place or format. Its
  transactions are missing from every figure.
- `... identical transaction(s)`: statements that probably overlap, so these are
  counted twice.
- `... would both be converted to ...`: two files need different names.

`... was modified after it was built` means a generated file was edited. The edit
is undone; change what it is generated from instead.
