# Track investments

There are two ways to record an investment, and you can use both in one
journal:

| | Value only | Units, with lots |
|---|---|---|
| The account holds | money: `$2,087.50` | units: `3 VTI` |
| Growth is recorded by | a valuation entry, whenever you check the balance | market prices (`P` directives) |
| Good for | pensions and 401(k)s, where you only see a balance | brokerage accounts where you buy and sell |
| hledger calculates | returns (`roi`) | cost basis, capital gains on each sale, holdings, returns |

Start with the simplest one that answers your questions.

## Value only

We assume:

1. Your investment lives in its own account, somewhere under `assets`.
2. You pay money into it — at least once, likely on a recurring basis.
3. Its value changes over time. You don't get a daily feed, so you record the
   current value manually whenever you receive a statement or check online.
4. You may occasionally withdraw money. This doesn't affect the calculations
   described below.

### Recording contributions

Create a journal file for contributions in `_manual`. For a pension with
quarterly contributions from a checking account:

```ledger
; sources/_manual/2026/pension.journal

2026-01-31 (BP) Vanguard 401k contribution
    assets:mybank:checking         $-1500.00
    assets:pension:vanguard

2026-10-31 (BP) Vanguard 401k contribution
    assets:mybank:checking         $-500.00
    assets:pension:vanguard
```

`main.journal` includes every file in `sources/_manual/*/`, so there is nothing
else to wire up.

### Recording valuations

When you receive a statement or check the value online, record it with a
balance assertion (`=`). The difference between the asserted value and the
running balance — the unrealized gain or loss — is posted to
`equity:unrealized_pnl`.

```ledger
2026-12-31 pension valuation
    assets:pension:vanguard        = $2087.50
    equity:unrealized_pnl
```

`equity:unrealized_pnl` sits in equity rather than income or expense. This is
accounting-correct: an unrealized gain and its later reversal (when you sell)
net to zero, which wouldn't be the case if you used an income account.

Your `register` for the pension account then shows a clear history:

```
2026-01-31 Vanguard 401k     assets:pension:vanguard  $1500.00   $1500.00
2026-10-31 Vanguard 401k     assets:pension:vanguard   $500.00   $2000.00
2026-12-31 pension valuation  assets:pension:vanguard   $87.50   $2087.50
```

### Computing return on investment

`hledger roi` computes two measures of investment performance:

**Internal rate of return (IRR)** — the single constant growth rate that,
applied to each contribution for the time it was invested, produces your
current portfolio value. It reflects the return _you_ earned, accounting for
the timing and size of contributions.

**Time-weighted return (TWR)** — ignores contribution timing and measures the
performance of the investment itself. This is the standard benchmark used by
fund managers, because it strips out the effect of when you happened to buy in.

If you made well-timed contributions, IRR > TWR. If timing worked against you,
IRR < TWR. A good description of the difference is on
[Investopedia](https://www.investopedia.com/terms/t/time-weightedror.asp).

hledger 2 computes TWR from the investment's value at the end of each day. If
you record valuations only occasionally, record one around large deposits and
withdrawals, so TWR can tell your money's timing from the market's.

Add it as a section of the overview dashboard in `hledger-build.toml`. `roi`
needs two account queries — one for the investment account(s), one for the
valuation entries. Setting `sections` replaces the default list, so repeat the
defaults you want to keep:

```toml
[reports.overview]
sections = [
  ["balancesheet", "--quarterly", "--market", "--infer-market-prices", "--chart=net"],
  ["incomestatement", "--yearly", "--cost", "--chart=net"],
  ["balance", "type:X", "not:expenses:taxes", "--yearly", "--depth", "2", "--sort-amount", "--cost", "--chart"],
  ["holdings", "--chart"],
  ["roi", "--investment", "acct:assets:pension", "--pnl", "acct:equity:unrealized_pnl", "-Y"],
]
```

`-Y` adds a per-year breakdown:

```
+-------++------------+------------++---------------+-----------+-------------+---------++-------++------------+----------+
|       ||      Begin |        End || Value (begin) |  Cashflow | Value (end) |     PnL ||   IRR || TWR/period | TWR/year |
+=======++============+============++===============+===========+=============+=========++=======++============+==========+
|     1 || 2025-01-01 | 2025-12-31 ||             0 | $2,000.00 |   $2,087.50 |  $87.50 || 8.12% ||      4.37% |    4.38% |
|     2 || 2026-01-01 | 2026-12-31 ||     $2,087.50 | $2,000.00 |   $4,186.50 |  $99.00 || 3.12% ||      2.42% |    2.42% |
+-------++------------+------------++---------------+-----------+-------------+---------++-------++------------+----------+
| Total || 2025-01-01 | 2026-12-31 ||             0 | $4,000.00 |   $4,186.50 | $186.50 || 4.43% ||      6.90% |    3.40% |
+-------++------------+------------++---------------+-----------+-------------+---------++-------++------------+----------+
```

To track multiple accounts in one report, broaden the `--investment` query:

```toml
"--investment", "acct:assets:pension or acct:assets:ira",
```

Or add a separate `roi` section for each account.

## Units, with lot tracking

When you buy shares in several batches and later sell some, each batch (a
**lot**) has its own purchase date and price. Tax rules usually care which
lots you sold, what they cost (the **cost basis**), and how long you held
them. hledger 2 tracks all of this:

- it records every purchase as a lot;
- when you sell, it picks the lots (FIFO by default), and adds the capital
  gain posting for you;
- it stops you selling more than you hold;
- `holdings` shows each position's cost, value, gains and age.

This matters most for taxable brokerage accounts. In a 401(k) or IRA, sales
aren't taxed, so the value-only approach is usually enough.

### Turn it on for a commodity

Declare the commodity with a `lots:` tag (and the cost basis method your tax
rules require: FIFO, LIFO, HIFO or AVERAGE):

```ledger
; commodities.journal
commodity 1,000.000 VTI  ; lots: FIFO
```

Then declare where hledger should post capital gains, with the Gain type:

```ledger
; accounts.journal
account assets:brokerage
account revenue:gains   ; type: G
```

Without this, hledger posts gains to `revenues:gain`.

### Record purchases and sales

Write trades with the usual `@` price. hledger works out the rest:

```ledger
; sources/_manual/2025/brokerage.journal
2025-03-03 Buy VTI
    assets:brokerage             2 VTI @ $260.00
    assets:mybank:checking

2025-09-02 Buy VTI
    assets:brokerage             1 VTI @ $295.00
    assets:mybank:checking

; sources/_manual/2026/brokerage.journal
2026-06-15 Sell VTI
    assets:brokerage            -2 VTI @ $320.00
    assets:mybank:checking
```

`hledger print -a` shows what hledger made of the sale: it took both units
from the oldest lot, and booked the gain, $2 × ($320 − $260):

```ledger
2026-06-15 Sell VTI
    assets:brokerage:{2025-03-03, $260.00}        -2 VTI {2025-03-03, $260.00} @ $320.00  ; ptype: dispose
    assets:mybank:checking                      $640.00
    revenue:gains                              $-120  ; ptype: gain, generated-posting:
```

Realised gains are revenue, so they appear in the income statement. The
metrics report leaves them out of your daily income (via `type:G` in
`exclude_revenue`), since they aren't part of your regular earnings.

### Add market prices

For current values and unrealised gains, hledger needs prices. Fetch them with
`hledger get --prices` (see [Fetch commodity prices](<./Fetch commodity prices.md>)),
or write them by hand:

```ledger
; prices/VTI.prices
P 2026-12-31 VTI $340.00
```

### See your holdings

Every dashboard has a holdings section. `hledger holdings --lots` shows each
lot:

```
Holdings on 2026-12-31

                                        ||       Date   Age      Units  Unit cost  Unit price  Total cost  Total value  Weight   UGain  UGain%    RGain   XIRR
========================================++=====================================================================================================================
 assets:brokerage:{2025-09-02, $295.00} || 2025-09-02  1.3y  1.000 VTI    $295.00     $340.00     $295.00      $340.00  100.0%  $45.00   15.3%           11.3%
----------------------------------------++---------------------------------------------------------------------------------------------------------------------
                                        ||                       1 VTI    $295.00                 $295.00      $340.00  100.0%  $45.00   15.3%  $120.00  15.3%
```

UGain is the unrealised gain on what you still hold, RGain the gains you have
realised by selling, and XIRR the annualised return.

### Returns for a lot-tracked account

`roi` works here too, with two details: `--pnl` must name the gains account,
so realised gains count as profit rather than as money taken out, and
`--value=then` values the holdings at each date's price:

```toml
["roi", "--investment", "acct:assets:brokerage", "--pnl", "acct:revenue:gains", "--value=then", "-Y"],
```

Use an account query for `--pnl`: `type:G` doesn't match the gain postings
there.

### Troubleshooting

hledger checks lot movements strictly. Errors like "no VTI lots available for
disposal" usually mean a missing or misdated purchase. The hledger manual's
[Lots and capital gains](https://hledger.org/hledger.html#lots-and-capital-gains)
chapter covers the syntax for picking specific lots, transfers between
accounts, fees, and more.

## `equity:unrealized_pnl` vs `virtual:unrealized_pnl`

Some guides use a `virtual:unrealized_pnl` account outside the normal
`assets`/`liabilities`/`equity` hierarchy for value-only valuations. The
trade-off:

**`equity:unrealized_pnl`** is accounting-correct — unrealized gains belong in
equity. It will appear in your `balancesheet` report, which gives an accurate
picture of net worth including paper gains.

**`virtual:unrealized_pnl`** keeps the balance sheet clean of fluctuating
paper gains. If you prefer this, adjust the `--pnl` query accordingly and add
`not:acct:virtual:unrealized_pnl` to any reports where you don't want it
appearing.
