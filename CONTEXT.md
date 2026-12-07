# jboot

An opinionated bootstrapper that turns a fresh Debian/Ubuntu machine (WSL or not) into jnariai's working environment in one copy-paste command.

## Language

### Running

**One-liner**:
The single copy-paste command in the README that downloads and starts jboot; the only supported entry point.
_Avoid_: Installer, bootstrap command

**Run**:
One execution of jboot, from launch to the final Summary.
_Avoid_: Session, job, install

**Step**:
One self-contained unit of setup that brings the machine to a desired state (e.g. Docker, lazygit, SSH key, zsh).
_Avoid_: Task, module, recipe, plugin

**Base Step**:
The hidden Step that installs the packages every other Step assumes, and that always runs first.
_Avoid_: Prerequisites, bootstrap step

**Requires**:
The relationship by which one Step needs another to have succeeded first; selecting a Step selects what it Requires.
_Avoid_: Depends on, needs

**Step Option**:
A per-Step setting with a default, chosen by answering a question in the interface or by a flag (e.g. whether the terminal has a Nerd Font).
_Avoid_: Setting, flag, preference

**Group**:
The heading a Step is listed under in the checklist and in `jboot list` (Shell, Git & GitHub, Docker). It only organises the display; it never changes what runs.
_Avoid_: Category, section

**Selection**:
The set of Steps chosen for a Run, after Requires have been added.
_Avoid_: Plan, checklist

### Outcomes

**Done**:
The Step changed the machine and reached its desired state.

**Already Done**:
The Step found the machine already in its desired state and changed nothing.
_Avoid_: Skipped (that means something else)

**Failed**:
The Step tried and did not reach its desired state.

**Skipped**:
The Step was not attempted because a Step it Requires Failed.

**Warning**:
A problem recorded against a Step that does not change its outcome (e.g. the Default shell could not be changed).
_Avoid_: Soft failure, partial success

**Summary**:
The end-of-Run report listing each Step in the Selection with its outcome.
_Avoid_: Report, results

**Follow-up**:
An action only the user can take after a Run (e.g. open a new terminal, paste the SSH key into GitHub), listed at the end of the Summary.
_Avoid_: Next steps, to-do, Warning (a Follow-up is not a problem)

### Shell

**Managed config**:
The `~/.zshrc` that jboot owns and rewrites on every Run; the user is not expected to edit it.
_Avoid_: dotfile, template (the template is its source, not the file)

**Backup**:
A timestamped copy of a previous `~/.zshrc` that a Run replaced.

**Local overrides**:
`~/.zshrc.local`: the user's own shell config, sourced last by the Managed config and never touched by jboot.

**Autosuggestions**:
Grey inline hints drawn from history, accepted with →; not Tab completion.
_Avoid_: Autocomplete

**Completions**:
Extra Tab-completion definitions for command-line tools.
_Avoid_: Autocomplete

**Prompt**:
The line shown before each command, drawn by Starship rather than an Oh My Zsh theme.
_Avoid_: Theme

**Prompt config**:
`~/.config/starship.toml`; created only when missing, after which it belongs to the user.

**Nerd Font**:
A terminal font with icon glyphs. It lives on the machine running the terminal app, not the machine running the shell, so jboot never installs one.

**Default shell**:
The user's recorded login shell.
_Avoid_: Login shell (as a separate term), chsh
