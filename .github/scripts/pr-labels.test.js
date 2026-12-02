'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { deriveLabels, TYPE_TO_KIND, SCOPE_TO_AREA, TYPE_FALLBACK_AREA } = require('./pr-labels.js');

const cases = [
  ['feat(provider): add AAAA records', ['kind/feature', 'area/provider']],
  ['fix(ubus): retry after a fresh login', ['kind/bug', 'area/ubus']],
  ['docs: describe the ACL', ['kind/documentation', 'area/docs']],
  ['chore(deps): update module x', ['kind/cleanup', 'area/deps']],
  ['refactor(config): split validation', ['kind/cleanup', 'area/config']],
  ['feat(provider)!: drop TTL support', ['kind/feature', 'kind/breaking-change', 'area/provider']],
  ['fix!: change the default owner', ['kind/bug', 'kind/breaking-change', 'area/uncategorized']],
  ['ci(pr): split workflows', ['area/ci']],
  ['ci: pin actions', ['area/ci']],
  ['test(e2e): resolve through dnsmasq', ['area/e2e']],
  ['perf(provider,ubus): batch calls', ['area/provider', 'area/ubus']],
  ['Fix(provider): capitalised type', ['kind/bug', 'area/provider']],
  ['feat(unknown): something', ['kind/feature', 'area/uncategorized']],
  ['Revert "fix(ubus): retry"', ['kind/bug', 'area/ubus']],
  ['Update README', ['area/uncategorized']],
  ['', ['area/uncategorized']],
];

for (const [title, expected] of cases) {
  test(`labels for ${JSON.stringify(title)}`, () => {
    assert.deepEqual(deriveLabels(title), expected);
  });
}

test('every derivable label exists in labels.yml', () => {
  const yml = fs.readFileSync(path.join(__dirname, '..', 'labels.yml'), 'utf8');
  const names = new Set([...yml.matchAll(/^- name: (.+)$/gm)].map((m) => m[1].trim()));
  const derivable = [
    ...Object.values(TYPE_TO_KIND),
    ...Object.values(SCOPE_TO_AREA),
    ...Object.values(TYPE_FALLBACK_AREA),
    'area/uncategorized',
    'kind/breaking-change',
    ...cases.flatMap(([, labels]) => labels),
  ];
  for (const label of derivable) {
    assert.ok(names.has(label), `${label} is missing from labels.yml`);
  }
});
