# Budget your finances

The [budget report](https://hledger.org/hledger.html#budget-report) compares your actual spending against goals you define with
periodic transaction rules. It shows performance as a percentage, and hides
accounts that have no budget goal.

This is _goal-based budgeting_: you set targets for specific accounts and
periods, then review how closely you hit them. It contrasts with envelope
budgeting (stricter, more work).

## Defining budget goals

Budget goals are written as periodic transaction rules (`~`) in a journal file.
The natural place is a file in `_manual`, since goals are hand-written and not
imported from a bank.

Create `sources/_manual/{year}/budget.journal`:

```ledger
; sources/_manual/2026/budget.journal

;; Monthly spending goals
~ monthly in 2026
    (expenses:food)                $400
    (expenses:transportation)       $80
    (expenses:housing:rent)       $1500
    (expenses:entertainment)       $100
```

The parentheses make these _unbalanced_ postings — they exist only to define
the goal amounts and don't affect your account balances.

## Enabling the report

The budget report is disabled by default. Enable it in `hledger-build.toml`:

```toml
[reports.budget]
enabled = true
# args    = ["balance", "--budget", "--no-elide", "--cost", "type:X"]
```

It then appears as the last section of each year's dashboard
(`reports/{year}.html`). Since hledger can't draw budget reports as charts yet,
this section is a table. It covers spending only (`type:X`), at cost, so that
transfers and investment trades don't show up as unbudgeted.

The goals are for the whole year, so while the year is in progress the table shows
how much of the year's budget you have used. Add `--monthly` to `args` for a
column per month.

To run it yourself, eg for the current month:

```bash
hledger -f main.journal balance --budget -p thismonth
```

See the [budget report docs](https://hledger.org/hledger.html#budget-report)
for more ways to customize it.
