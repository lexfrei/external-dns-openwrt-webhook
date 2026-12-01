# Pull Request

## Summary

Brief description of what this PR does and why.

## Changes

- List the key changes in this PR
- Focus on what changed and why, not how
- Keep it high-level and readable

## Testing

- [ ] Unit tests pass locally (`go test -race ./...`)
- [ ] Linters pass locally (golangci-lint v2.15.0 built with the Go version in go.mod: `golangci-lint run --build-tags=e2e ./...`)
- [ ] Markdown linting passes (`markdownlint-cli2 "**/*.md"`)
- [ ] E2E tests pass locally (`./hack/e2e.sh`), if the change touches the provider or the router ACL
- [ ] Manual testing completed (if applicable)

## Documentation

- [ ] README and docs/ updated (if needed)
- [ ] Code comments added for complex logic
- [ ] AGENTS.md updated (if workflow/standards changed)

## Checklist

- [ ] PR title follows Conventional Commits (`type(scope): description`); it sets the PR labels
- [ ] Every commit is signed off and passes `hack/check-commit-trailers.sh origin/master..HEAD`
- [ ] No secrets or credentials in code
- [ ] Breaking changes marked with `!` and documented (if any)
- [ ] Related issues referenced (if any)

## Additional Notes

Any additional information reviewers should know.
