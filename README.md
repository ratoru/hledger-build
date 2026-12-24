# hledger-build

A fast, incremental build system for [hledger](https://hledger.org/) personal
finance workflows. It converts raw bank CSV exports into hledger journal files
and generates standard financial reports automatically. I designed it to be an
easy entry point for plain-text accounting newcomers.

If you're new to the world of personal finance tracking, there is quite a bit
to learn before `hledger-build` will make sense to you. Fortunately, the world
of plain-text accounting is full of generous people who have written detailed
guides on how to get started. I did my best to consolidate the information here
in one place for you.

I suggest reading my guides in the following order:

1. [Why track your finances?](<./docs/01 Track your finances.md>)
2. [Learn accounting principles](<./docs/02 Learn accounting principles.md>)
3. [Automate your accounting](<./docs/03 Automate your accounting.md>)
4. [How to use hledger-build](<./docs/04 How to use hledger-build.md>)
5. Then continue with my [guides](./docs/guides) for more specific how-tos,
   like fetching commodity prices or AI integration.

If you'd like to dive in deeper, I recommend checking out [Further Reading](#further-reading) below.

## Features

- Fast, automatic, reproducible builds from raw bank CSVs
- Built for AI coding agents: an `AGENTS.md` that teaches them to categorize and
  clean your transactions with plain-text rules you review as a diff
- HTML dashboards with charts, made by hledger itself
- Additional personal financial metrics
- Investment lot tracking and capital gains, via hledger 2
- Opinionated starter layout

## Installation

Download a pre-built binary from the [releases page](https://github.com/ratoru/hledger-build/releases),
or install with Go:

```bash
go install github.com/ratoru/hledger-build/cmd/hledger-build@latest
```

This requires Go 1.27+ and places the binary in `~/go/bin/`. Make sure that directory is in your `PATH`.

## Quick Start

First, install [hledger 2](https://hledger.org/install.html) (2.0.2 or later).

Then, run

```bash
# Scaffold a new project
hledger-build init
# Run the full pipeline
hledger-build
# Browse the reports
open reports/index.html
# List the transactions that still need a category
hledger-build unknown
```

Then ask a coding agent (Claude Code, Codex, ...) in the project directory to
"categorize my uncategorized transactions". See
[Use AI with your finances](<./docs/guides/Use AI to interact with your finances.md>).
If you'd rather do it yourself, `hledger-build categorize` is an interactive
alternative (needs [fzf](https://github.com/junegunn/fzf)).

Upgrading hledger or `hledger-build` rebuilds everything automatically.

## Dev Setup

Please install

- hledger
- just
- [golangci-lint](https://golangci-lint.run/docs/welcome/install/local/)
- [pricehist](https://pypi.org/project/pricehist/)

## Further Reading

- [plaintextaccounting.org](https://plaintextaccounting.org) — community hub for plain-text accounting tools and workflows
- [hledger manual](https://hledger.org/hledger.html) — seriously, this is a good read!
- [Why plain-text accounting?](https://beancount.github.io/docs/command_line_accounting_in_context.html)
- [full-fledged-hledger](https://github.com/adept/full-fledged-hledger) — the multi-year, multi-account workflow that inspired hledger-build
- [hledger-flow](https://github.com/apauley/hledger-flow) — another automation tool for hledger workflows

## Credit

This project would not be possible without the following projects. I created
`hledger-build` to make PTA accessible to my friends, and I did not want to
write Haskell.

- [hledger](https://hledger.org/)
- [full-fledged-hledger](https://github.com/adept/full-fledged-hledger)
- [hledger-flow](https://github.com/apauley/hledger-flow)
