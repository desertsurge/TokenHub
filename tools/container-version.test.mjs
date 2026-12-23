import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

test('all image stages consume one overridable release version', () => {
  const dockerfile = readFileSync(new URL('../backend/Dockerfile', import.meta.url), 'utf8');
  const { version } = JSON.parse(readFileSync(new URL('../frontend/package.json', import.meta.url), 'utf8'));
  const [globals, ...stages] = dockerfile.split(/^FROM /m);
  assert.deepEqual(globals.match(/^ARG TOKENHUB_VERSION=.*$/gm), [`ARG TOKENHUB_VERSION=${version}`]);
  for (const name of ['backend-builder', 'image-bundle', 'runtime']) {
    const stage = stages.find(text => text.split('\n')[0].trim().endsWith(` AS ${name}`));
    assert.deepEqual(stage.match(/^ARG TOKENHUB_VERSION.*$/gm), ['ARG TOKENHUB_VERSION']);
    if (name === 'backend-builder') assert.match(stage, /main\.buildVersion=\$\{TOKENHUB_VERSION\}/);
    else assert.match(stage, /LABEL org\.opencontainers\.image\.version="\$\{TOKENHUB_VERSION\}"/);
  }
});
