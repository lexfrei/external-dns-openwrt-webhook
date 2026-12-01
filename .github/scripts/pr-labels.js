// Derives kind/* and area/* labels from a Conventional Commits PR title.
// Pure functions only: .github/workflows/pr-labels.yaml applies the result
// and pr-labels.test.js pins the mapping. Every area/* returned here must
// exist in .github/labels.yml.

'use strict';

const TYPE_TO_KIND = Object.freeze({
  feat: 'kind/feature',
  fix: 'kind/bug',
  docs: 'kind/documentation',
  chore: 'kind/cleanup',
  refactor: 'kind/cleanup',
});

const SCOPE_TO_AREA = Object.freeze({
  provider: 'area/provider',
  ubus: 'area/ubus',
  webhook: 'area/webhook',
  webhookserver: 'area/webhook',
  healthserver: 'area/webhook',
  api: 'area/webhook',
  cmd: 'area/webhook',
  config: 'area/config',
  ci: 'area/ci',
  github: 'area/ci',
  workflows: 'area/ci',
  pr: 'area/ci',
  lint: 'area/ci',
  labels: 'area/ci',
  docs: 'area/docs',
  development: 'area/docs',
  e2e: 'area/e2e',
  deps: 'area/deps',
  dependencies: 'area/deps',
  renovate: 'area/deps',
  release: 'area/release',
  container: 'area/release',
});

// Used only when no scope part maps.
const TYPE_FALLBACK_AREA = Object.freeze({
  ci: 'area/ci',
  docs: 'area/docs',
});

const TITLE_RE = /^(?<type>[a-z]+)(?:\((?<scope>[^)]+)\))?(?<breaking>!)?:\s+\S/;
// The title GitHub's "Revert" button writes.
const REVERT_RE = /^Revert\s+"(.+)"\s*$/;

function deriveLabels(title) {
  const trimmed = (title || '').trim();
  const revert = trimmed.match(REVERT_RE);
  const target = revert ? revert[1] : trimmed;

  // Lowercase only the part before the colon so `Fix:` still parses.
  const colon = target.indexOf(':');
  const normalised = colon >= 0 ? target.slice(0, colon).toLowerCase() + target.slice(colon) : target;
  const match = normalised.match(TITLE_RE);
  if (!match) {
    return ['area/uncategorized'];
  }

  const { type, scope, breaking } = match.groups;
  const labels = [];
  if (TYPE_TO_KIND[type]) labels.push(TYPE_TO_KIND[type]);
  if (breaking) labels.push('kind/breaking-change');

  const areas = (scope || '')
    .toLowerCase()
    .split(/[,/]/)
    .map((part) => SCOPE_TO_AREA[part.trim()])
    .filter(Boolean);
  if (areas.length === 0) {
    areas.push(TYPE_FALLBACK_AREA[type] || 'area/uncategorized');
  }
  labels.push(...areas);

  return [...new Set(labels)];
}

module.exports = { deriveLabels, TYPE_TO_KIND, SCOPE_TO_AREA, TYPE_FALLBACK_AREA };
