/**
 * Synthetic fixture files.
 *
 * The PNGs and the long text are generated on demand by
 * tests/fixtures/gen.py (Python standard library only) and are never
 * committed: see tests/fixtures/.gitignore.
 */
import { execFileSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import path from 'node:path';

export const fixtureDir = path.resolve(__dirname, '../../fixtures');
export const generatedDir = path.join(fixtureDir, 'generated');

export const fixtures = {
  /** 800x600 deterministic gradient. */
  normal: path.join(generatedDir, 'normal.png'),
  /** A second unmarked gradient, distinct from `normal`. */
  normal2: path.join(generatedDir, 'normal2.png'),
  /** Red-ish image whose "-Rot" file name marks it red. */
  red: path.join(generatedDir, 'synthetic-Rot.png'),
  /** Yellow-ish image for the anonymized-preview path. */
  yellow: path.join(generatedDir, 'synthetic-yellow.png'),
  /** Truncated PNG: must be rejected, never crash the server. */
  broken: path.join(generatedDir, 'broken.png'),
  /** Long German text for a text capture. */
  bigText: path.join(generatedDir, 'big.txt'),
};

/** Generate the fixtures once per run when they are missing. */
export function ensureFixtures(): void {
  if (Object.values(fixtures).every((file) => existsSync(file))) return;
  execFileSync('python3', [path.join(fixtureDir, 'gen.py')], { stdio: 'inherit' });
}
