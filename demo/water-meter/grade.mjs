// Runs in the step "grade". Reads the report of the hidden tests with the original code and judges it.
import { readFileSync, writeFileSync } from 'node:fs';
import { judge } from './lib/judge.mjs';
import { readReport } from './lib/report.mjs';

const { EVAL_NONCE, EVAL_OUT, EVAL_REPORT } = process.env;
const task = JSON.parse(readFileSync('/grader/task.json', 'utf8'));
const report = readReport(readFileSync(`${EVAL_OUT}/stdout`, 'utf8'), readFileSync(`${EVAL_OUT}/stderr`, 'utf8'));
const { solved, error, failToPass, broken } = judge(task, report);

writeFileSync(EVAL_REPORT, JSON.stringify({
  nonce: EVAL_NONCE,
  passed: solved,
  reason: error ? 'no-test-report' : solved ? 'solved' : 'tests-failed',
  detail: error ?? `${failToPass.join('/')} fixed, ${broken.length} broken`,
  tests: report.tests ?? {}
}));
