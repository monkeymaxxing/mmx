# MMX glossary

Use the glossary terms below in documentation. Define each glossary term in
plain words at first use in each document. In prose, always give the level
(controller machine, fleet, or node) so the reader never has to guess where
something happens. In YAML the nesting already shows the level, so
configuration keeps its short keys: `fleet_stages`, `nodes`, `node_tasks`, and
`task_block`. The
[configuration specification](design/configuration.md#node-tasks-and-task-blocks)
owns the exact structure and formatting.

| Term | Meaning |
|---|---|
| controller machine | The machine where you run `mmx` commands, such as a laptop or a CI machine. |
| controller process | One running `mmx` command on the controller machine. |
| controller fleet scheduler | Code inside the controller process that runs fleet stages in order and limits how many nodes work at once. |
| node | A Linux server that MMX manages. |
| project settings | `mmx_project_settings.yml`, the settings file that marks the project root; it contains no fleet stages. |
| playbook | A file at `playbooks/<name>.yml` that lists fleet stages in order and may declare command-line variables. |
| inventory | A file at `inventories/<name>.yml` that lists the nodes, how to reach them, and their groups. |
| fleet stage | One entry in `fleet_stages`: which nodes to use, and the node tasks each selected node runs. |
| node task | One entry in `node_tasks`: an action one node performs, a role call, or a node task block. |
| role | A reusable list of node tasks with declared inputs, stored in its own file. |
| node task block | A `task_block`: related node tasks grouped into phases such as `changes`, `validate`, `activate`, and `verify`. |
| fleet stage output | A named value that a fleet stage publishes for each of its nodes in `outputs`, which later fleet stages read as `{{ .outputs.<fleet stage>.<node>.<name> }}`. |
| playbook run | One recorded execution of a playbook, including attempts started by `mmx resume`. |
| node job | One attempt to execute one fleet stage on one node. |
| node runner executable | `mmx-runner`, the MMX program installed on each node. |
| node HTTPS API process | The long-running `mmx-runner serve` process (systemd unit `mmx-https-api.service`) that accepts the controller process's HTTPS connections on port 7443. |
| node SSH request process | An `mmx-runner` process started for one request over SSH; it exits when that request is done. |
| node job worker process | The `mmx-runner` process on the node that carries out one node job. The node job worker process keeps going if the connection drops. |
| reachability confirmation | A request the controller process sends over a new SSH or HTTPS connection for one change of one node job. The node records which kind of connection reached the node before or after the change. |
| owed restore | A durable record on the node that one module-owned file must return to its previous state unless the controller process confirms reachability in time. A systemd timer carries out the restore without the controller machine or node job worker process. |
| node change activation process | The `mmx-runner activate-change` process in `mmx-activate-change-<owed-restore-id>.service` activates and checks one proposed configuration change. The restore service can stop all processes in the activation service. |
| node owed restore process | The `mmx-runner run-owed-restore` process in `mmx-owed-restore-<owed-restore-id>.service` restores a module's recorded previous configuration. The node owed restore process runs without the node job worker process. |
| owed restore id | The 16 lowercase hexadecimal characters that identify one owed restore: its record and its units on the node. |
| node task execution engine | Code inside the node job worker process that runs node tasks in order and applies their conditions, retries, time limits, and phases. |
| module | The code that does the work of one node task, such as `file`, `apt_package`, or `greeting`. A node task names exactly one module and writes the module's inputs below the name. In user overviews, distinguish **built-in modules** (core and official extra) from **custom modules** (written in `external_modules/`). |
| core module | A built-in module compiled into MMX's node runner executable, such as `file`, `apt_package`, or `systemd_service`. |
| official extra module | A built-in module written in Starlark, a small language with Python-like syntax. The MMX project writes, tests, and ships official extra modules in `official_extra_modules/` beside `mmx`, in the same release. An official extra module is never copied into a project. |
| custom module | A module the project writes in its `external_modules/<name>/` directory: a Starlark script (`module.star`) or, for special needs, any executable (`module_executable`). MMX's CLI output and detailed reference docs also call it a **module of the project's own**. |
| primitive | One of the functions through which every module reads or changes a node, such as `read_file`, `write_file`, or `run_command`. A Starlark script calls the same primitives as the core modules. |
| module description | A module's inputs, outputs, and examples. A core module's is built in; every other module has the file `module_description.yml`. |
| tracked input | An input declared by a node task block's `changes` section, such as a file, a package version, or a Git checkout. MMX remembers the tracked input by its hash so MMX knows that a restart or command is still owed. |
| command record | What MMX keeps on a node for a `shell` task with `only_when_tracked_inputs_changed: true`: the tracked inputs the command last ran with. |
| helper node | A node that a `for_each_node` iteration works on for the loop's node, such as the load balancer. A `--limit` still reaches the helper node. |
| one-time playbook | A dated playbook in `one_time_playbooks/` for work that happens once on every node the playbook selects. |
| secret | A value that MMX hides in output and saved runs, such as a password: from the vault, from `secrets_from_env`, or from an output read with `content_is_secret: true`. |
| vault | The encrypted file of secrets in the project, `secrets_vault.age` unless `vault_file` names another file. |
| vault passphrase | The passphrase that encrypts and opens the vault; MMX asks for it at a terminal or reads it from `MMX_VAULT_PASSWORD_FILE`, `MMX_VAULT_PASSWORD`, or `--vault-password-file`. |
| secret key | The name of one secret in the vault or in `secrets_from_env`. |

MMX supports exactly two connection types between the controller machine and
a node: SSH and HTTPS. Name SSH or HTTPS when the difference matters; otherwise
write "the connection". Preserve standard terms such as SSH host key,
hostname, and `known_hosts`. The [How MMX works page](../how-it-works.md)
introduces MMX's glossary terms for users.
