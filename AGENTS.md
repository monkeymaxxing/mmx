# MMX development

## Product goal

Small, boring, agent-first Linux configuration management in pure Go: one clear
happy path, explicit names that humans and coding agents read cleanly, minimal
dependencies, and safe remote execution and recovery without heavy platform
bloat. Reject operational theater and unnecessary layers.

**Read the [documentation map](docs/changing-mmx/documentation-map.md) before you change
behavior, a name that users read, or a document.** The documentation map says
which document owns each kind of fact, how module pages are built, and what
else to update when something changes. Keep each fact in the document that
owns it.

The acceptance contracts live in [docs/changing-mmx/acceptance.md](docs/changing-mmx/acceptance.md), not
in the README. Use the acceptance contracts, including the typical deployment
and the criteria for a correctness blocker, for completion and review.

The [design plan](docs/changing-mmx/design/README.md) owns
the [product principles](docs/changing-mmx/design/README.md#product-principles),
priorities, the record of what is built, and the remaining work; read it
before changing code, tests, or requirements. Test the intended behavior and
failure cases; keep documentation consistent with what the implementation and
tests actually prove. Follow the [implementation rules](docs/changing-mmx/implementation-rules.md)
and check every change against them.

## Names that users read

Every command, flag, file name, configuration key, YAML field, result field, environment
variable, error, and document must name its subject explicitly. A developer
reading one line without context must know which thing each name means. Use
`ssh_port` when another kind of port exists, and distinguish requested values
from observations, such as `expected_http_status_code` and `http_status_code`.
Avoid abbreviations that need decoding; standard tool names, `ssh`, `id`,
`vars`, `path`, and `url` can stay when clear. One word has one meaning.
File names say what they hold; settings and playbooks stay in separate files.

Use `env` for environment variables and `config` for configuration in names.
Use `dir` in a label without a verb whose value is a directory path, such as
`state_dir`. Use `directory` with a verb (`create_home_directory`) or in
the plural (`created_parent_directories`). Also use `directory` as the whole
name or at the start of a name (`directory_change`). In prose, write
environment variables, configuration, and directory in full. The
[naming design](docs/changing-mmx/design/modules.md#env-config-and-dir-have-one-spelling)
gives the complete spelling rule. Check every new public name before it
reaches users.

Follow the [documentation writing rules](docs/changing-mmx/documentation-map.md#writing-rules)
for the reader, terms, examples, and current-build text.

## Public terminology and examples

Use the exact terms in the [MMX glossary](docs/changing-mmx/glossary.md) when
writing documentation, CLI text, or user-facing names. Define each glossary
term in plain words at first use in each document, and give the level
(controller machine, fleet, or node) in prose; YAML keeps its short keys
(`fleet_stages`, `nodes`, `node_tasks`, `task_block`). The
[How MMX works page](docs/how-it-works.md) introduces the terms for users.

## Compatibility between releases

**MMX is released (since 0.1.0). Every change keeps the promises in
[Compatibility between releases](docs/changing-mmx/design/README.md#compatibility-between-releases).**

- A patch release, such as 0.1.1, holds fixes and documentation changes
  and makes no incompatible change. New commands, modules, and fields make
  the next release a minor release, such as 0.2.0, and so does an
  incompatible change to a project file, a command, a flag, or a result
  field; the minor release's notes give the edit that a project needs.
- A new node runner executable reads the command records and service records
  that the node runner executables of all earlier releases wrote.
  If command or service record formats change, keep a reader of the old
  format, with a test that reads records an earlier release's node runner
  executable wrote.
- The saved state on the controller machine, `.mmx/`, needs no migration: an
  upgrade may discard it.

Within the compatibility promises above:

- Implement the current agreed design directly. Delete superseded code and
  replace or remove tests that assert discarded behavior.
- Do not add backward-compatibility layers, legacy-state readers, migrations,
  deprecation paths, or historical-format fixtures beyond the promises above.
  Existing code and tests do not create a compatibility requirement. Add a
  compatibility requirement only for a concrete need explicitly agreed with
  the user.
- Test correctness and behavior we still intend to support: real resource
  changes, failure recovery, concurrency, validation, and the user workflows in
  the design. A regression test is useful when the test protects real resource
  changes, failure recovery, concurrency, validation, or a user workflow in
  the design. A regression test is not a reason to preserve a design we have
  replaced.
- Update implementation, tests, and owning documentation together. Remove
  superseded requirements when the design changes; do not preserve them through
  exceptions or legacy sections. Reset disposable test state when its format
  changes instead of writing migration machinery for it.

Full-disk, interrupted-write, and broader competing-controller fault testing
remain later hardening work, not gates for a release.

Documents describe the current build only. Delete completed plans, fixed
findings, superseded results, and "we found X, so now Y" narratives; git history
keeps them. Keep temporary investigation material outside the repository.

Before VM tests or test-environment maintenance, follow
[testing guide](docs/changing-mmx/testing.md). The testing guide owns environment paths,
locking, ports, and isolation from other projects' test environments.

Before adding a core module or package manager, follow the
[guide to adding a core module](docs/changing-mmx/adding-core-modules.md). The guide to
adding a core module owns the code entry points, shared execution rules, and
required verification. The guide to adding a core module also owns the division between
shared package handling and package-manager-specific code.

Before adding or changing an official extra module, follow the
[guide to adding an official extra module](docs/changing-mmx/adding-official-extra-modules.md).
The guide to adding an official extra module owns the files a module
consists of, the rules every script keeps, the sections of a module's page,
and the required tests.
