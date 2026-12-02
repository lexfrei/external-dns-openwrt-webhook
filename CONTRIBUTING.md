# Contributing

These conventions apply to everyone, human or AI agent. Agents also read [AGENTS.md](AGENTS.md).

## Issues

Report bugs and request features in the [GitHub issues](https://github.com/lexfrei/external-dns-openwrt-webhook/issues) of this repository, using the issue templates. For a bug, include the webhook, OpenWrt and external-dns versions and the webhook log. Report security problems privately as described in [SECURITY.md](SECURITY.md), not in a public issue.

## Development setup

You need Go (the version in `go.mod`), and docker for the end-to-end tests. Build, test, lint and run instructions are in [docs/development/](docs/development/setup.md); the architecture is described in [docs/development/architecture.md](docs/development/architecture.md). Write a failing test first, then the change. Every check listed there runs in CI and must pass.

## Commits

Follow [Conventional Commits](https://www.conventionalcommits.org/) and sign off every commit (Developer Certificate of Origin):

```bash
git commit --signoff --message "fix(provider): revert staged changes when the request is cancelled"
```

Types: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`. Mark a breaking change with `!` after the type or scope, or a `BREAKING CHANGE:` footer.

The subject is imperative and specific; `fix`, `wip` and `update` are not subjects. The body explains why the change is made: the diff already shows what changed. Write for a reader who has only `git log`: no review-iteration or planning vocabulary (`address review comments`, `pass 2`, `as discussed`) and no bare issue number in place of the explanation. Wrap the body at about 72 columns.

### One commit, one logical change

A commit carries one fix, one feature or one refactor, together with its tests. When a commit needs to change during review, rewrite it (`git commit --amend`, or a `fixup` in `git rebase --interactive`) instead of stacking a correction on top. The branch should read as if each change had been right the first time.

### References

A commit that fixes a defect introduced by an earlier commit carries a `Fixes:` trailer with at least 12 characters of the hash and the full subject, on one unbroken line:

```bash
git log --max-count=1 --abbrev=12 --format='Fixes: %h ("%s")' <sha>
```

`Fixes: #N` is not used, so that `Fixes:` always points at a commit. Use `Closes: #N` when the change fully resolves an issue and `Refs: #N` for partial work. Order the trailers as references (`Fixes:`, `Closes:`, `Refs:`), then `Assisted-by:`, then `Signed-off-by:`.

### AI attribution

When an AI agent wrote or materially assisted with a commit, add exactly one trailer:

```text
Assisted-by: LLM
```

It discloses that a model took part, not which one. No model or vendor name anywhere: not in a trailer (`Co-authored-by:`, `Generated-by:`), not in a byline, not in a PR description or comment, and no `Generated with` line. No `Claude-Session:` trailer and no URL to an assistant session or transcript in a commit, a PR description or a comment.

## Review blockers

Each of these on its own blocks a merge:

- **Commit message.** A subject outside Conventional Commits, a body that narrates the diff, review-iteration vocabulary, a missing `Signed-off-by:`.
- **Trailers.** A model or vendor name in any attribution, an `Assisted-by:` value other than `LLM`, a session trailer or transcript link.
- **Code comments.** A comment must say what the code cannot: why this way and not the obvious one, a constraint the types do not carry, an external anchor, a trap. A comment that narrates the next line, restates a signature, logs a change, talks to the reviewer, or stands in for a fix (a TODO or warning where the code should have changed) blocks.
- **Undisclosed machine authorship.** Several of the comment tells above in a commit without an `Assisted-by: LLM` trailer.

## Commit message versus PR body

The commit message is the permanent record. It says what was broken or missing and for whom, the exact error string when there is one, why this design and not the obvious alternative, and one line on how it was tested.

The PR body is read once, next to the commits, and does not repeat them. It says what is broken or missing and what that costs, one sentence per commit, and only what no single commit can carry: results that need the whole series, questions to the reviewer, open doubts.

## Pull requests

- The title is in Conventional Commits form, `type(scope): description`.
- Open the pull request as a draft and mark it ready when CI passes.
- Start the body from [.github/pull_request_template.md](.github/pull_request_template.md) and keep every section; `gh pr create --body-file` replaces the template, so copy it first. Link the issue the PR addresses.
- Pull requests are merged with a merge commit, so every commit on the branch lands in `master` as written. Squash and rebase merges are disabled.

CI checks every commit in a pull request for the `Signed-off-by:` trailer and the attribution rules above. CI checks that the PR title follows Conventional Commits, and labels the PR from its title.

## Review expectations

- A bug fix includes a behavioural regression test that fails without the fix.
- A claim about a set ("every caller", "never happens") is backed by a grep or stated as a mechanism.
- Disagreement carries a mechanism: a code path, a number, a spec clause, a failing test.
