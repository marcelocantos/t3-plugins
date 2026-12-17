// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Single-source guard for pace: the meter (usage/pace.go) computes pace and serves
// pace_percent, gap_percent and pace_line. The panel draws served values and must not
// integrate the burn profile or derive pace from elapsed time itself. This check fails
// `make test` if UI source does either. Usage: bun scripts/check-single-pace.ts [srcDir]

import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';

const forbidden: [RegExp, string][] = [
  [/weekday_shares/, 'reads the burn profile weekday shares'],
  [/burn_profile/, 'reads the burn profile'],
  [/getUTCDay|getDay\(/, 'does weekday arithmetic'],
  [/remainingTimePercent/, 'derives pace from elapsed time'],
  [/PROVIDER_COMPANY|providerNames|windowNames|OPEN_USED_PERCENT|isUntouchedUsage|isRockBottomRemaining|readingWindow|bedrock/i, 'keeps its own presentation table or threshold (the meter serves state, label and company)'],
];

const root = process.argv[2] ?? join(import.meta.dir, '..', 'src');
const files: string[] = [];
const walk = (dir: string) => {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) walk(path);
    else if (/\.(ts|tsx)$/.test(name) && !/\.test\./.test(name)) files.push(path);
  }
};
walk(root);

const failures: string[] = [];
let drawsServedLine = false;
for (const path of files) {
  const lines = readFileSync(path, 'utf8').split('\n');
  lines.forEach((line, i) => {
    for (const [pattern, why] of forbidden) {
      if (pattern.test(line)) failures.push(`${path}:${i + 1}: ${why}: ${line.trim()}`);
    }
    if (line.includes('pace_line')) drawsServedLine = true;
  });
}
if (!files.length) failures.push(`no UI sources found under ${root}`);
if (!drawsServedLine) failures.push('no UI source reads the served pace_line');
if (failures.length) {
  console.error('pace must come from the meter, not the UI:\n' + failures.join('\n'));
  process.exit(1);
}
console.log(`single-source pace check: ${files.length} UI files clean`);
