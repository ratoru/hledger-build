# Fetching commodity prices automatically

When you hold assets in a currency or commodity other than your default one —
foreign currency, stocks, ETFs — hledger needs market prices to value them:
for the `holdings` report, for unrealised gains, and for `--value`/`-X`
conversions.

hledger 2 can fetch them itself, with `hledger get --prices`. hledger-build
doesn't fetch anything: fetching needs the network and gives different answers
on different days, so it's a step you run when you want fresh prices. The
price files then become ordinary inputs, which hledger-build tracks like any
other.

---

## How it works

`hledger get --prices` looks for a `prices/` directory next to your main
journal. If it contains a `getprices` script, hledger:

1. works out your base currency (the commodity your existing prices are quoted
   in, or else your most-used commodity);
2. for every other commodity in the journal, runs
   `getprices BASECUR COMMODITY START END`, from that commodity's first
   transaction until today;
3. merges the results into `prices/COMMODITY.prices`, keeping the prices
   already there (new prices for dates already present are discarded).

Your `main.journal` includes the price files, so every report sees them.

---

## Step 1: install pricehist

hledger's example `getprices` script uses
[pricehist](https://pypi.org/project/pricehist/):

```bash
uv tool install pricehist   # or: pip install pricehist
```

Verify it works:

```bash
pricehist fetch yahoo "EURUSD=X" -s 2026-01-01 -e 2026-01-31 -o ledger
```

---

## Step 2: add the getprices script

Download hledger's script into `prices/` and make it executable:

```bash
mkdir -p prices
curl -fsSL -o prices/getprices \
  https://raw.githubusercontent.com/hledgerorg/hledger/2.0.2/hledger/embeddedfiles/file-layouts/default/prices/getprices
chmod +x prices/getprices
```

If you already have a `getprices` script from hledger 2.0, 2.0.1 or a 1.99
preview, replace it with this one: the old script could run shell commands
contained in a commodity symbol, and upgrading hledger doesn't update your copy.

It knows which pricehist source to use for currencies, cryptocurrencies and
stock tickers. Edit it to change sources, or to skip commodities you don't
want priced (its `SKIPCOMMS` variable). You can also write your own: any
program that takes those 3-4 arguments and prints `P` directives will do.

---

## Step 3: fetch

Preview what would run, then fetch:

```bash
hledger -f main.journal get --prices --dry-run
hledger -f main.journal get --prices
```

Run it again whenever you want newer prices; only new dates are added.
`hledger-build coverage` shows how old the latest ones are.

---

## Step 4: include the prices from `main.journal`

```ledger
; main.journal
include commodities.journal
include accounts.journal
include sources/_manual/*/*.journal
include prices/*.prices
include sources/imports.journal
```

hledger 2 treats an `include` glob that matches nothing as an error, so add
this line after the first fetch. Run `hledger-build`: every report is rebuilt
with the new prices, and later fetches trigger a rebuild only when a price
file actually changed.

---

## Symbols vs ISO codes

Fetched prices use ISO codes (`USD`, `EUR`). If your journal writes a symbol
instead, declare the code as an alias of it in `commodities.journal`, so both
mean the same commodity:

```ledger
commodity $1,000.00  ; alias: USD
commodity €1.000,00  ; alias: EUR
```

Amounts and prices written as `USD` are then converted to `$` when hledger
reads them.

---

## Using the prices

- `holdings` (on every dashboard) values your lot-tracked investments at the
  latest price and shows unrealised gains. See
  [Track investments](<./Track investments.md>).
- The dashboards' balance sheets use `--market`, so prices show up in your net
  worth straight away. `-X` converts to one commodity of your choice, eg in a
  dashboard section: `["balancesheet", "--monthly", "-X", "$", "--chart=net"]`.
- The metrics report values net worth and runways at market prices too.

---

## Tips

**Manual price files:** for assets without market data (a house, a private
company), write `P` directives by hand into `prices/SYMBOL.prices`. Keep
these files to `P` lines only (no comments): `get` refuses to update a price
file that contains anything else, to avoid losing it.

**Checking available sources:** `pricehist sources` lists all supported price
providers (Yahoo Finance, Coinbase, ECB, Bank of Canada, and more).

**Automating the fetch:** if you'd like prices fetched before each build, run
both in one go: `hledger -f main.journal get --prices && hledger-build`.
