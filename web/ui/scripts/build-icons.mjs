// Builds public/icons.svg, a sprite of the Material Symbols listed in
// scripts/icons.txt. Run `npm run icons` after adding a name to the list.
import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const src = resolve(root, 'node_modules/@material-symbols/svg-400/outlined');
const names = readFileSync(resolve(root, 'scripts/icons.txt'), 'utf8')
  .split('\n')
  .map((s) => s.trim())
  .filter(Boolean);

const symbols = [...new Set(names)].sort().map((name) => {
  const svg = readFileSync(resolve(src, `${name}.svg`), 'utf8');
  const viewBox = svg.match(/viewBox="([^"]+)"/)[1];
  const body = svg.replace(/^<svg[^>]*>/, '').replace(/<\/svg>\s*$/, '');
  return `<symbol id="${name}" viewBox="${viewBox}">${body}</symbol>`;
});

writeFileSync(
  resolve(root, 'public/icons.svg'),
  `<svg xmlns="http://www.w3.org/2000/svg">${symbols.join('')}</svg>\n`,
);
console.log(`icons.svg: ${symbols.length} symbols`);
