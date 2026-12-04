# Conformance corpus

Each directory under `fixtures/` is one fixture: an `expect.json` file and one rendering per language it lists. A Go rendering is one `go.txtar` archive, a Protocol Buffers rendering is one `proto.txtar` archive, and a TypeScript rendering is a `ts/` directory. The expectation file names, in language-neutral terms, what an analyzer must and must not report for each logical name, and each rendering's `fixture.json` binds those names to a file and a line. A row reporting a finding about a subject also carries that subject's `ref`, so the runner matches the finding by identity at its site: `go run ./cmd/deadset-gen -refs` writes every ref `contract/grammar/symbol-ref.md` derives from the site, `deadset-corpus check` refuses a row with no ref or one that differs from the derived one, and a row whose line declares several names, or whose subject the derivation does not read (a parameter, an import binding, an ambient module), carries a ref written by hand from the grammar.

## Where the rules are

- [`corpus.json`](corpus.json) states the layout, the closed vocabularies an expectation draws from, the subject shapes and the runner: how a rendering is loaded and configured, how a logical name resolves, how a report answers each row, the closed world, the setup failures, the suppression phase, the capabilities a gap may name and the results.
- [`expect.schema.json`](expect.schema.json) and [`fixture.schema.json`](fixture.schema.json) shape the two files of a fixture.
- [`conformance.schema.json`](conformance.schema.json) shapes the declared gaps an analyzer commits, and [`conformance-results.schema.json`](conformance-results.schema.json) the results document a run writes.
- A fixture may cite the analysis rules it pins in `rules`, each by its id on [the analysis pages](../contract/grammar/analysis.md). `corpus.json` classifies every rule under `rules`: `liveness` for a rule that adds a root, a use or a retention, `not_liveness` for any other, each with the languages that follow it. A rule with more than one language, once a fixture cites it, is cited by at least one fixture rendered in every one of them. A liveness rule is pinned only by a `none` row that names it in `witnesses`, a row whose answer depends on that rule, in each language of its scope; any other rule by a citation. A rule not so pinned is listed in `rules.uncited` as `defines-a-term`, `refusal-only` with its command-line vector, `witness-owed` with the ledger row that owes its witness, or `runner-cannot-render` with the limit and the product tests that pin it.
- No fixture is exempt from its result. A product that does not produce one finding yet declares a gap for that code row, naming the rule, and the runner admits it only where the product's last tagged release already lacked the finding.

## Running it

The `corpus` Go package of this module is the one runner and checker, and `cmd/deadset-corpus` puts them on the command line:

- `deadset-corpus run --language=LANG --gaps=conformance.json --tagged=RESULTS -- ANALYZER` answers every fixture rendered in the language through the analyzer's `analyze` and `print-retained` verbs, and the facts document `analyze --facts` writes where the fixture names `facts`, and writes the results document; `--tagged` names the results record of the product's last tagged release, which every declared gap is justified by. A product linked into its caller, as deadset's schema reader is, is answered through `corpus.Run` with an in-process `Analyzer` instead.
- `deadset-corpus check` holds every fixture to the format, the vocabularies and the rule-coverage rule above.
- `deadset-corpus agree FIRST SECOND` compares two analyzers' results on the expectations both answer.
