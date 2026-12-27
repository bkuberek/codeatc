// Select and gate a release without mutating Git or GitHub. See versioning.md.
const {execFileSync} = require('node:child_process');
const fs = require('node:fs');

function ignoredNumbers(value) {
  if (!value.trim()) return new Set();
  if (!/^\s*[1-9][0-9]*(\s*,\s*[1-9][0-9]*)*\s*$/.test(value)) {
    throw new Error('ignore_issues must contain comma-separated positive issue numbers');
  }
  return new Set(value.split(',').map(n => Number(n.trim())));
}

const required = ['tests', 'lint', 'hygiene', 'setup-local'];
const failed = job => ['failure', 'timed_out', 'cancelled'].includes(job.conclusion);
const testJob = name => /^(unit|system|browser) \((no database|sqlite|postgres)\)$/.test(name);
const bot = item => item.user?.login === 'github-actions[bot]' && item.user?.type === 'Bot';
const labeled = (issue, label) => issue.labels?.some(value => (value.name || value) === label);

function commitRows(body, repo) {
  return [...body.matchAll(/^\| Commit \| \[`[0-9a-f]{12}`\]\(https:\/\/github\.com\/([^\s)]+)\/commit\/([0-9a-f]{40})\) \|$/gm)]
    .filter(match => match[1] === repo).map(match => match[2]);
}

async function selectCandidate({history, current, green, issues, comments, ancestor, repo, ignore = ''}) {
  const ignored = ignoredNumbers(ignore);
  let candidate = '';
  for (const sha of history) {
    if (sha === current) break;
    if (current && !ancestor(current, sha)) break;
    if (await green(sha)) { candidate = sha; break; }
  }
  if (!candidate) return {candidate: '', blockers: [], bypassed: []};
  const blockers = [], bypassed = [];
  for (const issue of await issues()) {
    if (!labeled(issue, 'ci-failure') || !['untriaged', 'bug'].some(label => labeled(issue, label))) continue;
    const texts = [issue, ...await comments(issue.number)].filter(bot).map(item => item.body || '');
    const commits = texts.flatMap(body => commitRows(body, repo));
    if (commits.length === 0 || commits.some(sha => ancestor(sha, candidate))) {
      (ignored.has(issue.number) ? bypassed : blockers).push(issue.number);
    }
  }
  return {candidate, blockers, bypassed};
}

function main(env = process.env, run = (cmd, args) => execFileSync(cmd, args, {encoding: 'utf8', maxBuffer: 64 * 1024 * 1024}).trim()) {
  const git = (...args) => run('git', args);
  const repo = env.GH_REPO;
  const pages = endpoint => JSON.parse(run('gh', ['api', '--paginate', '--slurp', endpoint]));
  const ancestor = (a, b) => {
    try {
      const result = JSON.parse(run('gh', ['api', `repos/${repo}/compare/${b}...${a}`]));
      if (!['behind', 'identical', 'ahead', 'diverged'].includes(result.status)) throw Error('Missing compare status');
      return ['behind', 'identical'].includes(result.status);
    } catch (error) {
      if (/\bHTTP 404\b/.test(String(error.stderr || error.message))) return false;
      throw error;
    }
  };
  const reason = (env.RERUN_REASON || '').trim();
  if (/[\r\n]/.test(reason) || reason.length > 500) throw Error('rerun_reason must be one line of at most 500 characters');
  const overrides = new Map();
  let flakes;
  const trustedTexts = issue => [issue, ...pages(`repos/${repo}/issues/${issue.number}/comments?per_page=100`).flat()]
    .filter(bot).flatMap(item => (item.body || '').split(/^### /m));
  const recordedFlake = (sha, job) => {
    flakes ??= pages(`repos/${repo}/issues?state=all&labels=ci-failure,flake&per_page=100`).flat()
      .filter(issue => !issue.pull_request && labeled(issue, 'ci-failure') && labeled(issue, 'flake')).flatMap(trustedTexts);
    return flakes.some(body => commitRows(body, repo).includes(sha)
      && body.split('\n').some(line => line.startsWith(`| Job | [${job}](https://github.com/${repo}/actions/runs/`)));
  };
  const history = git('rev-list', '--first-parent', 'HEAD').split('\n');
  // Use the highest version reachable on main as the release floor, even after a manual tag.
  const tag = git('-c', 'versionsort.suffix=-', 'tag', '--merged', 'HEAD', '--list', 'v[0-9]*', '--sort=-version:refname').split('\n')[0];
  const current = tag ? git('rev-parse', `${tag}^{commit}`) : '';
  return selectCandidate({history, current, ancestor, repo, ignore: env.IGNORE_ISSUES || '',
    green: async sha => {
      const runs = pages(`repos/${repo}/actions/workflows/ci.yml/runs?branch=main&event=push&head_sha=${sha}&per_page=100`).flatMap(p => p.workflow_runs);
      for (const run of runs) {
        if (run.head_sha !== sha || run.head_branch !== 'main' || run.event !== 'push' || run.head_repository?.full_name !== repo) continue;
        for (let attempt = run.run_attempt; attempt >= 1; attempt--) {
          const jobs = pages(`repos/${repo}/actions/runs/${run.id}/attempts/${attempt}/jobs?per_page=100`).flatMap(p => p.jobs);
          if (!required.every(name => jobs.some(job => job.name === name)
            && jobs.filter(job => job.name === name).every(job => job.conclusion === 'success'))) continue;
          const unrecorded = new Set();
          for (let previous = 1; previous < attempt; previous++) {
            const earlier = pages(`repos/${repo}/actions/runs/${run.id}/attempts/${previous}/jobs?per_page=100`).flatMap(p => p.jobs);
            const legs = earlier.filter(job => testJob(job.name) && failed(job));
            for (const job of earlier.filter(job => failed(job) && (required.includes(job.name) || testJob(job.name)))) {
              const covered = job.name === 'tests'
                ? legs.length > 0 && legs.every(leg => recordedFlake(sha, leg.name))
                : testJob(job.name) && recordedFlake(sha, job.name);
              if (!covered) unrecorded.add(job.name);
            }
          }
          if (unrecorded.size && !reason) continue;
          if (unrecorded.size) overrides.set(sha, [...unrecorded]);
          return true;
        }
      }
      return false;
    },
    issues: async () => {
      const found = new Map();
      for (const label of ['untriaged', 'bug']) {
        for (const issue of pages(`repos/${repo}/issues?state=open&labels=ci-failure,${label}&per_page=100`).flat()) {
          if (!issue.pull_request) found.set(issue.number, issue);
        }
      }
      return [...found.values()];
    },
    comments: async n => pages(`repos/${repo}/issues/${n}/comments?per_page=100`).flat(),
  }).then(result => {
    const link = n => `[#${n}](https://github.com/${repo}/issues/${n})`;
    const summary = ['### Release candidate', '', `Current tag: ${tag || '(none)'}.`,
      `Candidate: ${result.candidate || '(no new green commit)'}.`,
      `Dry run: ${env.DRY_RUN === 'true'}.`, '',
      ...result.blockers.map(n => `- Blocked by ${link(n)}.`),
      ...result.bypassed.map(n => `- Owner bypass: ${link(n)}.`)];
    if (overrides.has(result.candidate)) summary.push(`- Owner rerun override for ${result.candidate}: ${overrides.get(result.candidate).join(', ')}; ${reason}`);
    if (result.blockers.length) console.log(`::warning title=Release blocked::${result.blockers.map(n => '#' + n).join(', ')}`);
    if (result.blockers.length) summary.push('', 'No new tag: resolve or explicitly bypass the blocking issues. A manual run can still repair the existing release.');
    fs.appendFileSync(env.GITHUB_STEP_SUMMARY, summary.join('\n') + '\n');
    fs.appendFileSync(env.GITHUB_OUTPUT, `candidate=${result.candidate}\ncurrent=${tag}\nbump=${Boolean(result.candidate && !result.blockers.length)}\n`);
    const notes = result.bypassed.map(n => `- ${link(n)}`);
    if (overrides.has(result.candidate)) notes.push(`- Commit ${result.candidate}; earlier failed jobs: ${overrides.get(result.candidate).join(', ')}; owner reason: ${reason}`);
    fs.writeFileSync(env.RELEASE_NOTES, notes.length
      ? '## Release gate overrides\n\nThe owner explicitly released past these failures:\n\n' + notes.join('\n') + '\n' : '');
    console.log(summary.join('\n'));
    return result;
  });
}

module.exports = {selectCandidate, ignoredNumbers, main};
if (require.main === module) main().catch(error => { console.error(error.message); process.exitCode = 1; });
