const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const {selectCandidate, ignoredNumbers, main} = require('./release-candidate.cjs');
const base = 'a'.repeat(40), parent = 'b'.repeat(40), tip = 'c'.repeat(40), side = 'd'.repeat(40);
const row = sha => `| Commit | [\`${sha.slice(0, 12)}\`](https://github.com/example/repo/commit/${sha}) |`;
const bot = {login: 'github-actions[bot]', type: 'Bot'};
const ledger = {user: bot, labels: ['ci-failure', 'untriaged']};
const fixture = extra => ({repo: 'example/repo', history: [tip, parent, base], current: base,
  green: async sha => sha === parent, issues: async () => [], comments: async () => [],
  ancestor: (a, b) => a === b || a === base || (a === parent && b === tip), ...extra});

test('red tip chooses green parent; no history older than current tag', async () => {
  assert.equal((await selectCandidate(fixture())).candidate, parent);
  assert.equal((await selectCandidate(fixture({green: async sha => sha === base}))).candidate, '');
});

test('at the tag releases nothing and does not query CI or issues', async () => {
  const unexpected = () => { throw Error('unexpected query'); };
  assert.deepEqual(await selectCandidate(fixture({history: [base], green: unexpected, issues: unexpected})),
    {candidate: '', blockers: [], bypassed: []});
});

test('candidate and older failures block, a newer failure does not', async () => {
  const result = await selectCandidate(fixture({issues: async () => [
    {...ledger, number: 1, body: row(parent)}, {...ledger, number: 2, body: row(base)}, {...ledger, number: 3, body: row(tip)}]}));
  assert.deepEqual(result.blockers, [1, 2]);
});

test('a merged side commit and recurrence comments block', async () => {
  const config = fixture({issues: async () => [{...ledger, number: 4, body: row(tip)}],
    comments: async () => [{user: bot, body: row(side)}]});
  const ancestor = config.ancestor;
  config.ancestor = (a, b) => a === side || ancestor(a, b);
  assert.deepEqual((await selectCandidate(config)).blockers, [4]);
});

test('unknown metadata blocks conservatively and bypass is limited to named issues', async () => {
  const result = await selectCandidate(fixture({ignore: '4, 6', issues: async () => [
    {...ledger, number: 4, body: row(parent)}, {...ledger, number: 5, body: 'No ledger row'}, {...ledger, number: 6, body: row(tip)}]}));
  assert.deepEqual(result.blockers, [5]);
  assert.deepEqual(result.bypassed, [4]);
  for (const input of ['all', '1,,2', '-1', '1\n2', '0', '1;echo']) assert.throws(() => ignoredNumbers(input));
});

// Exercise the real adapter and outputs with recorded API shapes. No subprocesses, token, or network.
function adapter(t, {atTag = false, issue = false, ignore = '', earlierSuccess = false, quarantineFailed = false, missingRequired = false, requiredConclusion, fork = false, nonPush = false} = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'release-candidate-'));
  t.after(() => fs.rmSync(dir, {recursive: true, force: true}));
  const env = {GH_REPO: 'example/repo', DRY_RUN: 'true', IGNORE_ISSUES: ignore,
    GITHUB_OUTPUT: path.join(dir, 'outputs'), GITHUB_STEP_SUMMARY: path.join(dir, 'summary'), RELEASE_NOTES: path.join(dir, 'notes')};
  const calls = [];
  const run = (cmd, args) => {
    calls.push([cmd, ...args].join(' '));
    if (cmd === 'git') {
      if (args[0] === 'rev-list') return (atTag ? [base] : [tip, parent, base]).join('\n');
      if (args.includes('versionsort.suffix=-') && args.includes('tag')) return 'v0.3.0';
      if (args[0] === 'rev-parse') return base;
      if (args[0] === 'cat-file') return '';
      if (args[0] === 'merge-base') {
        if (fixture().ancestor(args[2], args[3])) return '';
        throw Object.assign(Error('not ancestor'), {status: 1});
      }
    }
    if (cmd === 'gh') {
      const endpoint = args.at(-1);
      if (endpoint.includes('/compare/')) {
        const [b, a] = endpoint.split('/compare/')[1].split('...');
        return JSON.stringify({status: fixture().ancestor(a, b) ? 'behind' : 'ahead'});
      }
      if (endpoint.includes('/workflows/ci.yml/runs?')) {
        const sha = new URL('https://api.example/' + endpoint).searchParams.get('head_sha');
        return JSON.stringify([{workflow_runs: [{id: 10, head_sha: sha, head_branch: 'main', event: nonPush ? 'workflow_dispatch' : 'push',
          head_repository: {full_name: fork ? 'example/fork' : 'example/repo'}, run_attempt: earlierSuccess ? 2 : 1,
          conclusion: sha === parent && !earlierSuccess ? 'success' : 'failure'}]}]);
      }
      if (endpoint.includes('/attempts/') && endpoint.includes('/jobs?')) {
        const attempt = Number(endpoint.match(/attempts\/(\d+)/)[1]);
        const lastRun = calls.filter(call => call.includes('/workflows/ci.yml/runs?')).at(-1);
        const sha = lastRun.match(/head_sha=([a-f0-9]+)/)[1];
        const passed = earlierSuccess ? attempt === 1 : sha === parent || quarantineFailed;
        return JSON.stringify([{jobs: [
          ...['tests', 'lint', 'hygiene', 'setup-local'].filter(name => !(missingRequired && name === 'lint'))
            .map(name => ({name, conclusion: requiredConclusion !== undefined ? requiredConclusion : (passed ? 'success' : 'failure')})),
          {name: 'quarantine', conclusion: quarantineFailed ? 'failure' : 'success'}]}]);
      }
      if (endpoint.includes('/issues?')) return JSON.stringify([issue ? [{...ledger, number: 42, body: row(earlierSuccess ? tip : parent)}] : []]);
      if (endpoint.endsWith('/comments?per_page=100')) return '[[]]';
    }
    throw Error(`Unexpected call: ${cmd} ${args.join(' ')}`);
  };
  return {env, calls, run, read: name => fs.readFileSync(env[name], 'utf8')};
}

test('dry-run adapter selects green parent without any mutation', async t => {
  const f = adapter(t);
  const result = await main(f.env, f.run);
  assert.equal(result.candidate, parent);
  assert.match(f.read('GITHUB_OUTPUT'), /bump=true/);
  assert.match(f.read('GITHUB_STEP_SUMMARY'), /Dry run: true/);
  assert.ok(f.calls.some(call => call.startsWith('git -c versionsort.suffix=- tag')));
  assert.ok(f.calls.every(call => !/push|reset|checkout|--method|--input/.test(call.replace('event=push', ''))));
});

test('dry-run adapter names blocking untriaged issue in summary with its link', async t => {
  const messages = [];
  t.mock.method(console, 'log', value => messages.push(value));
  const f = adapter(t, {issue: true});
  await main(f.env, f.run);
  assert.ok(messages.some(value => value.startsWith('::warning title=Release blocked::#42')));
  assert.match(f.read('GITHUB_OUTPUT'), /bump=false/);
  assert.match(f.read('GITHUB_STEP_SUMMARY'), /Blocked by \[#42\]\(https:\/\/github.com\/example\/repo\/issues\/42\)/);
});

test('dry-run at the tag outputs no candidate and no publication', async t => {
  const f = adapter(t, {atTag: true});
  await main(f.env, f.run);
  assert.match(f.read('GITHUB_OUTPUT'), /^candidate=\ncurrent=v0.3.0\nbump=false\n$/);
  assert.ok(!f.calls.some(call => call.startsWith('gh ')));
});

test('earlier successful attempt qualifies and named bypass is written to release notes', async t => {
  const f = adapter(t, {earlierSuccess: true, issue: true, ignore: '42'});
  assert.equal((await main(f.env, f.run)).candidate, tip);
  assert.match(f.read('RELEASE_NOTES'), /https:\/\/github.com\/example\/repo\/issues\/42/);
  assert.match(f.read('GITHUB_OUTPUT'), /bump=true/);
  assert.ok(f.calls.some(call => call.includes('/attempts/1/jobs?')));
});

test('API errors fail closed', async t => {
  const f = adapter(t);
  await assert.rejects(main(f.env, (cmd, args) => {
    if (cmd === 'gh') throw Error('API unavailable');
    return f.run(cmd, args);
  }), /API unavailable/);
  assert.ok(!fs.existsSync(f.env.GITHUB_OUTPUT));
});


test('dry-run chooses a commit whose only failure is non-required quarantine', async t => {
  const f = adapter(t, {quarantineFailed: true});
  assert.equal((await main(f.env, f.run)).candidate, tip);
  assert.match(f.read('GITHUB_OUTPUT'), /bump=true/);
});

test('missing required check disqualifies the attempt', async t => {
  const f = adapter(t, {missingRequired: true});
  assert.equal((await main(f.env, f.run)).candidate, '');
  assert.match(f.read('GITHUB_OUTPUT'), /bump=false/);
});


test('skipped, pending and cancelled required jobs never qualify', async t => {
  for (const requiredConclusion of ['skipped', null, 'cancelled']) {
    const f = adapter(t, {requiredConclusion});
    assert.equal((await main(f.env, f.run)).candidate, '');
  }
});

test('fork and non-push runs never qualify even if required jobs passed', async t => {
  for (const option of [{fork: true}, {nonPush: true}]) {
    const f = adapter(t, {quarantineFailed: true, ...option});
    assert.equal((await main(f.env, f.run)).candidate, '');
    assert.ok(!f.calls.some(call => call.includes('/attempts/')));
  }
});


test('user bug reports never block; comments require the ledger bot and repository', async () => {
  const result = await selectCandidate(fixture({issues: async () => [
    {number: 1, labels: ['bug'], body: ''}, {...ledger, number: 2, body: row(tip)}],
    comments: async () => [
      {user: {login: 'alpha', type: 'User'}, body: row(parent)},
      {user: bot, body: row(parent).replace('example/repo', 'beta/other')},
      {user: {...bot, type: 'User'}, body: row(parent)}]}));
  assert.deepEqual(result.blockers, []);
});

test('compare API handles missing commits and rejects other errors', async t => {
  for (const status of ['behind', 'identical', 'ahead', 'diverged', 'missing', 'error']) {
    const f = adapter(t, {issue: true});
    const run = (cmd, args) => {
      if (args.at(-1).includes('/compare/') && args.at(-1).endsWith('...' + parent)) {
        if (status === 'missing') throw Error('gh: Not Found (HTTP 404)');
        if (status === 'error') throw Error('HTTP 503');
        return JSON.stringify({status});
      }
      return f.run(cmd, args);
    };
    if (status === 'error') await assert.rejects(main(f.env, run), /503/);
    else assert.deepEqual((await main(f.env, run)).blockers, ['behind', 'identical'].includes(status) ? [42] : []);
  }
});

const jobRow = name => `| Job | [${name}](https://github.com/example/repo/actions/runs/10/job/1) |`;

test('later green attempts require flake evidence for each earlier failed job or an explicit reason', async t => {
  for (const name of ['setup-local', 'lint', 'hygiene', 'unit (sqlite)', 'system (postgres)', 'browser (sqlite)']) {
    for (const evidence of [false, true, 'wrong-commit', 'wrong-job', 'untrusted', 'timed_out', 'cancelled']) {
      const f = adapter(t, {quarantineFailed: true});
      const run = (cmd, args) => {
        const endpoint = args.at(-1);
        if (cmd === 'gh' && endpoint.includes('/workflows/')) {
          const data = JSON.parse(f.run(cmd, args));
          data[0].workflow_runs[0].run_attempt = 2;
          return JSON.stringify(data);
        }
        if (cmd === 'gh' && endpoint.includes('/attempts/1/')) {
          return JSON.stringify([{jobs: [{name, conclusion: ['timed_out', 'cancelled'].includes(evidence) ? evidence : 'failure'},
            ...(name.includes(' (') ? [{name: 'tests', conclusion: 'failure'}] : [])]}]);
        }
        if (cmd === 'gh' && endpoint.includes('labels=ci-failure,flake')) {
          return JSON.stringify([evidence && !['timed_out', 'cancelled'].includes(evidence) ? [{...ledger, labels: ['ci-failure', 'flake'], number: 9,
            user: evidence === 'untrusted' ? {login: 'alpha', type: 'User'} : bot,
            body: row(evidence === 'wrong-commit' ? parent : tip) + '\n' + jobRow(evidence === 'wrong-job' ? 'unit (no database)' : name)}] : []]);
        }
        return f.run(cmd, args);
      };
      const eligible = evidence === true && name.includes(' (');
      assert.equal((await main(f.env, run)).candidate, eligible ? tip : evidence === 'wrong-commit' && name.includes(' (') ? parent : '');
      f.env.RERUN_REASON = 'Owner reviewed the runner outage';
      assert.equal((await main(f.env, run)).candidate, tip);
      if (!eligible) assert.match(f.read('RELEASE_NOTES'), /Owner reviewed the runner outage/);
    }
  }
});

test('workflow isolates previews, repairs manual publications, and renders the released tag', () => {
  const workflow = fs.readFileSync(path.join(__dirname, '../.github/workflows/release.yml'), 'utf8');
  assert.match(workflow, /inputs.dry_run != true && 'release-main' \|\| format\('release-preview-\{0\}', github.run_id\)/);
  assert.match(workflow, /steps.tag.outputs.tag != '' \|\| github.event_name == 'workflow_dispatch'/);
  assert.match(workflow, /git describe --tags --abbrev=0 --match 'v\[0-9\]\*' origin\/main/);
  assert.match(workflow.split('  homebrew:')[1], /ref: refs\/tags\/\$\{\{ needs.version.outputs.tag \}\}/);
});
