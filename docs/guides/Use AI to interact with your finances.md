# Use AI with your finances

An AI coding agent can do the tedious parts of plain-text accounting:
writing the rules that categorize and clean up your transactions, and digging
through your reports for trends. hledger-build sets your project up for this, and keeps you
in control: the agent edits text files, hledger-build validates them, and you
review the diff before committing.

## How it fits together

`hledger-build init` writes an `AGENTS.md` file at the root of your project.
Coding agents (Claude Code, Codex, OpenCode, Cursor and others) read it
automatically. It tells the agent:

- which files it may edit (each source's `categorization.rules`, and the
  Cleaning section of its `main.rules`) and which are generated and off limits;
- how hledger's rules work, including the details agents tend to get wrong;
- the loop for categorizing, and how to verify each change;
- that reviews are read-only, and which hledger queries answer common
  questions;
- the ground rules: never touch your original statements, ask before creating
  accounts or editing hand-written journals, never commit.

You can edit `AGENTS.md` to add your own conventions, eg "Uber is always
`expenses:transportation:rideshare`" or "I'm saving for a house; flag anything
that slows that down."

## Choose a model: private or convenient

Your ledger is a complete record of your financial life. Decide where it goes
before pointing an agent at it:

- **A cloud model** (eg Claude, GPT) is the most capable, but the agent sends
  what it reads (transaction descriptions, amounts, account names) to that
  provider.
- **A local model** keeps everything on your machine. With
  [Ollama](https://ollama.com), `ollama launch opencode` starts the OpenCode
  agent on a local model (Ollama can launch some other agents the same way). Pick a model with tool
  calling and a context window of at least 64k tokens; see Ollama's
  [OpenCode guide](https://docs.ollama.com/integrations/opencode). Small
  models handle a few transactions at a time better than a whole year, and
  struggle more with long multi-step tasks, so try a small batch first.

Whichever you use, start from a clean git state, so the diff shows exactly
what the agent did.

## Categorize transactions

Ask, for example:

> Categorize my uncategorized transactions. Ask me about anything ambiguous.

The agent will:

1. run `hledger-build unknown` to see what's uncategorized, most frequent
   payees first, with each transaction's CSV record;
2. add rules to the source's `categorization.rules`;
3. rebuild, run `hledger-build check`, and inspect
   `git diff -- 'reports/*-all.journal'`, which shows every transaction whose
   account changed;
4. repeat, then summarize what it did and ask about what it couldn't decide
   (Amazon orders, Venmo, transfers between your own accounts...).

Then review it yourself:

```bash
git diff -- sources/                       # the rules it wrote
git diff -- 'reports/*-all.journal'        # what they changed
```

Commit when you're happy. The rules are plain text, so they keep working
without the agent: next month, most new transactions are categorized as soon
as you run `hledger-build`, and the agent only needs to handle new payees.

You can also categorize without an agent, using the interactive
`hledger-build categorize`, or by editing `categorization.rules` while
`hledger-build unknown` shows what's left.

## Clean up descriptions

Bank descriptions are often cryptic: `SQ *BLUE BOTTLE COFFEE #1234`,
`AMZN Mktp US*2K4L1`. Ask, for example:

> Clean up the transaction descriptions so the payee names are readable.

The agent adds rules to the Cleaning section of each source's `main.rules`.
hledger 2's rules can rewrite a value with functions (`capitalize`,
`replace`, `substr`...) and with parts of the match, so no script is needed.
Rules match the original CSV values, so cleaning never changes how a
transaction is categorized. Review it the same way: `git diff -- sources/`
for the rules, `git diff -- 'reports/*-all.journal'` for the effect.

## Review your finances

Ask, for example:

> How did my spending in the last three months compare to the same months
> last year? Anything unusual?

> Which recurring payments do I have, and did any start or change this year?

> Am I on track with my savings rate this year?

`AGENTS.md` makes reviews read-only: the agent runs hledger reports
(`incomestatement`, `balance` by category, `register`, `holdings`) and
`hledger-build metrics`, and doesn't change any file. It also tells the agent
to mention uncategorized transactions or a half-finished month, since both
skew the numbers, and to show the figures and periods it used, so you can
check them in your dashboards.

## Why not categorize with AI during the build?

You could call a model from a `preprocess` script to fill in an account
column for each CSV row. hledger-build doesn't recommend it: the same
statement could be categorized differently on every run, builds get slow,
and the decisions aren't written down anywhere you can review. Having an
agent write rules gives you the speed of AI and the reproducibility of
plain-text rules.

---

AI tools change quickly; the tool names above may be out of date by the time
you read this. The workflow doesn't depend on them: any agent that reads
`AGENTS.md` and can run commands will do.
